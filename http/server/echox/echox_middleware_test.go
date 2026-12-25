package echox

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestBodyLoggingPolicy(t *testing.T) {
	const route = "POST:/orders/:id"
	const body = `{"items":[[{"Token":"private"}]]}`
	for _, tc := range []struct {
		name         string
		config       Config
		wantRequest  bool
		wantResponse bool
	}{
		{name: "metadata only by default"},
		{
			name:         "fallback captures JSON",
			config:       Config{FallbackBodyLogging: true},
			wantRequest:  true,
			wantResponse: true,
		},
		{
			name: "explicit opt in without fallback",
			config: Config{BodyLoggingPaths: map[string]BodyLogOptions{
				route: {Request: true},
			}},
			wantRequest: true,
		},
		{
			name: "explicit metadata only overrides fallback",
			config: Config{
				FallbackBodyLogging: true,
				BodyLoggingPaths:    map[string]BodyLogOptions{route: {}},
			},
		},
		{
			name: "explicit capture limit",
			config: Config{
				FallbackBodyLogging: true,
				BodyLoggingPaths:    map[string]BodyLogOptions{route: {Request: true, Response: true, MaxBytes: 8}},
			},
		},
		{
			name: "response blacklist still applies",
			config: Config{
				FallbackBodyLogging:       true,
				BlacklistRouteLogResponse: map[string]struct{}{route: {}},
			},
			wantRequest: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := captureEchoxLogs(t)
			tc.config.SensitiveFields = map[string]struct{}{"token": {}}
			e := newAccessLogTestRouter(tc.config)
			e.POST("/orders/:id", func(c *echo.Context) error {
				got, err := io.ReadAll(c.Request().Body)
				if err != nil || string(got) != body {
					t.Errorf("request body = %q, err = %v", got, err)
				}
				return c.JSONBlob(http.StatusCreated, got)
			})
			req := httptest.NewRequest(http.MethodPost, "/orders/42", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, "application/json; charset=utf-8")
			req.Header.Set(echo.HeaderXRequestID, "test-request")
			res := httptest.NewRecorder()
			e.ServeHTTP(res, req)

			if res.Code != http.StatusCreated || res.Body.String() != body {
				t.Fatalf("response = (%d, %q)", res.Code, res.Body.String())
			}
			entry := readAccessLog(t, output)
			if entry["request_id"] != "test-request" || entry["status_code"] != float64(http.StatusCreated) ||
				entry["path"] != "/orders/:id" {
				t.Fatalf("unexpected access log metadata: %v", entry)
			}
			for key, wanted := range map[string]bool{"request_body": tc.wantRequest, "response_body": tc.wantResponse} {
				value, present := entry[key]
				if present != wanted {
					t.Errorf("%s present = %t, want %t", key, present, wanted)
				}
				if present {
					encoded, err := json.Marshal(value)
					if err != nil || string(encoded) != `{"items":[[{"Token":"[REDACTED]"}]]}` {
						t.Errorf("%s = %s, err = %v", key, encoded, err)
					}
				}
			}
		})
	}
}

func TestBodyLoggingDoesNotRejectLargeJSON(t *testing.T) {
	output := captureEchoxLogs(t)
	body := `{"data":"` + strings.Repeat("x", 2<<20) + `"}`
	e := newAccessLogTestRouter(Config{FallbackBodyLogging: true})
	e.POST("/snapshot", func(c *echo.Context) error {
		got, err := io.ReadAll(c.Request().Body)
		if err != nil || string(got) != body {
			t.Errorf("handler received %d bytes, want %d (err %v)", len(got), len(body), err)
		}
		return c.JSONBlob(http.StatusCreated, got)
	})

	for _, length := range []int64{int64(len(body)), -1} {
		req := httptest.NewRequest(http.MethodPost, "/snapshot", strings.NewReader(body))
		req.ContentLength = length
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		res := httptest.NewRecorder()
		e.ServeHTTP(res, req)

		if res.Code != http.StatusCreated || res.Body.String() != body {
			t.Fatalf("response = %d and %d bytes, want %d and %d bytes",
				res.Code, res.Body.Len(), http.StatusCreated, len(body))
		}
		entry := readAccessLog(t, output)
		if entry["request_body"] != nil || entry["response_body"] != nil {
			t.Fatal("oversized JSON was included in the access log")
		}
	}
}

func TestBodyLoggingOnlyReadsWithHandler(t *testing.T) {
	output := captureEchoxLogs(t)
	const prefix = `{"valid":true}`
	e := newAccessLogTestRouter(Config{FallbackBodyLogging: true})
	e.POST("/partial", func(c *echo.Context) error {
		buf := make([]byte, len(prefix))
		if _, err := io.ReadFull(c.Request().Body, buf); err != nil {
			return err
		}
		return c.NoContent(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/partial", strings.NewReader(prefix+" unread data"))
	req.ContentLength = -1
	body := &countingRequestBody{ReadCloser: req.Body}
	req.Body = body
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	res := httptest.NewRecorder()
	e.ServeHTTP(res, req)

	if res.Code != http.StatusNoContent || body.bytesRead != len(prefix) {
		t.Fatalf("response = %d, body bytes read = %d, want %d and %d", res.Code, body.bytesRead,
			http.StatusNoContent, len(prefix))
	}
	if entry := readAccessLog(t, output); entry["request_body"] != nil {
		t.Fatal("partially consumed body was included in the access log")
	}
}

type countingRequestBody struct {
	io.ReadCloser
	bytesRead int
}

func (r *countingRequestBody) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.bytesRead += n
	return n, err
}

func TestBodyLoggingPreservesDownloads(t *testing.T) {
	output := captureEchoxLogs(t)
	data := bytes.Repeat([]byte("%PDF-1.7\n"), 1<<17)
	e := newAccessLogTestRouter(Config{FallbackBodyLogging: true})
	e.GET("/download", func(c *echo.Context) error {
		return c.Stream(http.StatusOK, "application/pdf", bytes.NewReader(data))
	})
	res := httptest.NewRecorder()
	e.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/download", nil))

	if res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), data) {
		t.Fatalf("download = %d and %d bytes, want 200 and %d bytes", res.Code, res.Body.Len(), len(data))
	}
	if entry := readAccessLog(t, output); entry["response_body"] != nil {
		t.Fatal("download body was included in the access log")
	}
}

func TestRequestIDSurvivesSkippedAccessLog(t *testing.T) {
	output := captureEchoxLogs(t)
	e := newAccessLogTestRouter(Config{
		SkipLoggingPaths:    map[string]struct{}{"POST:/quiet": {}},
		FallbackBodyLogging: true,
	})
	e.POST("/quiet", func(c *echo.Context) error {
		if id := c.Response().Header().Get(echo.HeaderXRequestID); id != "correlation-1" {
			t.Errorf("handler sees request ID %q, want correlation-1", id)
		}
		return c.NoContent(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodPost, "/quiet", strings.NewReader(`{"ok":true}`))
	req.Header.Set("X-Correlation-ID", "correlation-1")
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	res := httptest.NewRecorder()
	e.ServeHTTP(res, req)

	if res.Code != http.StatusNoContent || res.Header().Get(echo.HeaderXRequestID) != "correlation-1" {
		t.Fatalf("unexpected response: %d, headers=%v", res.Code, res.Header())
	}
	if output.Len() != 0 {
		t.Errorf("skipped route logged: %s", output.String())
	}
}

func TestAccessLogReportsHandlerErrorStatus(t *testing.T) {
	output := captureEchoxLogs(t)
	e := newAccessLogTestRouter(Config{})
	e.GET("/denied", func(c *echo.Context) error {
		return echo.NewHTTPError(http.StatusForbidden, "denied")
	})
	res := httptest.NewRecorder()
	e.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/denied", nil))

	entry := readAccessLog(t, output)
	message, _ := entry["error"].(string)
	if res.Code != http.StatusForbidden || entry["status_code"] != float64(res.Code) || entry["level"] != "warn" ||
		!strings.Contains(message, "denied") {
		t.Errorf("response = %d, access log = %v", res.Code, entry)
	}
}

func TestAccessLogReportsCustomErrorHandlerResponse(t *testing.T) {
	output := captureEchoxLogs(t)
	e := newAccessLogTestRouter(Config{FallbackBodyLogging: true})
	conflict := errors.New("record already exists")
	calls := 0
	e.HTTPErrorHandler = func(c *echo.Context, err error) {
		calls++
		if err != conflict {
			t.Errorf("error handler got %v, want %v", err, conflict)
		}
		if err := c.JSONBlob(http.StatusConflict, []byte(`{"message":"conflict"}`)); err != nil {
			t.Errorf("write conflict response: %v", err)
		}
	}
	e.POST("/records", func(c *echo.Context) error {
		return conflict
	})

	res := httptest.NewRecorder()
	e.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/records", nil))

	if res.Code != http.StatusConflict || calls != 1 {
		t.Fatalf("response status = %d, error handler calls = %d; want 409 and 1", res.Code, calls)
	}
	entry := readAccessLog(t, output)
	if entry["status_code"] != float64(res.Code) || entry["level"] != "warn" || entry["error"] != conflict.Error() {
		t.Errorf("unexpected access log: %v", entry)
	}
	body, _ := entry["response_body"].(map[string]any)
	if body["message"] != "conflict" {
		t.Errorf("logged response body = %v, want conflict message", body)
	}
}

func newAccessLogTestRouter(cfg Config) *echo.Echo {
	cfg.CorsConfig = middleware.CORSConfig{AllowOrigins: []string{"https://example.test"}}
	return New(cfg).Echo()
}

func captureEchoxLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	previousLogger, previousTimeFormat := log.Logger, zerolog.TimeFieldFormat
	t.Cleanup(func() {
		log.Logger, zerolog.TimeFieldFormat = previousLogger, previousTimeFormat
	})
	observability.NewLog(observability.LogConfig{Writer: &output})
	output.Reset()
	return &output
}

func readAccessLog(t *testing.T, output *bytes.Buffer) map[string]any {
	t.Helper()
	var entry map[string]any
	if err := json.Unmarshal(output.Bytes(), &entry); err != nil {
		t.Fatalf("expected one access log, got %q: %v", output.String(), err)
	}
	output.Reset()
	return entry
}
