package echox

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability"
	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/rs/zerolog"
	zlog "github.com/rs/zerolog/log"
)

type bodyLogWriter struct {
	http.ResponseWriter
	body       *bytes.Buffer
	statusCode int
}

func (w bodyLogWriter) Write(b []byte) (int, error) {
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

func (w *bodyLogWriter) WriteHeader(statusCode int) {
	w.statusCode = statusCode
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *bodyLogWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *bodyLogWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("hijacker not supported")
	}
	return h.Hijack()
}

func (w *bodyLogWriter) Push(target string, opts *http.PushOptions) error {
	if p, ok := w.ResponseWriter.(http.Pusher); ok {
		return p.Push(target, opts)
	}
	return http.ErrNotSupported
}

func (w *bodyLogWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func redactSensitiveFields(data map[string]any, sensitiveFields map[string]struct{}) {
	for key, val := range data {
		if _, ok := sensitiveFields[key]; ok {
			data[key] = "[REDACTED]"
			continue
		}

		switch typed := val.(type) {
		case map[string]any:
			redactSensitiveFields(typed, sensitiveFields)

		case []any:
			for _, item := range typed {
				if m, ok := item.(map[string]any); ok {
					redactSensitiveFields(m, sensitiveFields)
				}
			}
		}
	}
}

func truncateBodyLog(body map[string]any, maxSize int) any {
	if len(body) == 0 {
		return nil
	}

	jsonBytes, err := json.Marshal(body)
	if err != nil {
		return body
	}

	if len(jsonBytes) <= maxSize {
		return body
	}

	truncated := string(jsonBytes[:maxSize])
	return truncated + fmt.Sprintf("... [truncated, total size: %d bytes]", len(jsonBytes))
}

func log(blacklistRouteLogResponse map[string]struct{}, sensitiveFields map[string]struct{}, skipLoggingPaths map[string]struct{}) echo.MiddlewareFunc {
	const maxBodySize = 1 << 20    // 1MB - limit untuk read body dari request
	const maxLogBodySize = 4 << 10 // 10KB - limit untuk log body

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			res := c.Response()

			requestID := c.Request().Header.Get("X-Request-ID")
			if requestID == "" {
				requestID = c.Request().Header.Get("X-Correlation-ID")
			}
			if requestID == "" {
				requestID = uuid.NewString()
			}

			ctx := observability.SetRequestID(c.Request().Context(), requestID)
			c.SetRequest(c.Request().WithContext(ctx))

			c.Response().Header().Set("X-Request-ID", requestID)
			req := c.Request()
			if req.Method == http.MethodOptions &&
				req.Header.Get(echo.HeaderOrigin) != "" &&
				req.Header.Get(echo.HeaderAccessControlRequestMethod) != "" {
				return next(c)
			}

			method := req.Method
			path := c.Path()
			key := method + ":" + path

			_, skipLogging := skipLoggingPaths[key]
			if skipLogging {
				return next(c)
			}

			// Query params
			queryParams := c.QueryParams()
			reqQueryParams := make(map[string]any, len(queryParams))
			for k, values := range queryParams {
				if len(values) == 1 {
					reqQueryParams[k] = values[0]
				} else {
					reqQueryParams[k] = values
				}
			}

			// Request body (JSON only)
			var reqBody map[string]any
			ctReq := req.Header.Get("Content-Type")
			if strings.HasPrefix(ctReq, "application/json") && req.Body != nil {
				limited := io.LimitReader(req.Body, maxBodySize+1)
				bodyBytes, err := io.ReadAll(limited)
				if err != nil {
					return err
				}
				if len(bodyBytes) > maxBodySize {
					return echo.NewHTTPError(http.StatusRequestEntityTooLarge, "request body too large")
				}

				req.Body = io.NopCloser(bytes.NewReader(bodyBytes))

				if len(bodyBytes) > 0 {
					var tmp map[string]any
					if err := json.Unmarshal(bodyBytes, &tmp); err == nil {
						redactSensitiveFields(tmp, sensitiveFields)
						reqBody = tmp
					}
				}
			}

			var respBody map[string]any
			_, blacklisted := blacklistRouteLogResponse[key]

			blw := &bodyLogWriter{
				body:           bytes.NewBuffer(nil),
				ResponseWriter: res,
			}
			c.SetResponse(blw)

			start := time.Now()
			err := next(c)
			duration := time.Since(start)

			// parse response body kalau perlu
			if !blacklisted {
				ctResp := res.Header().Get("Content-Type")
				if strings.Contains(ctResp, "application/json") {
					if json.Unmarshal(blw.body.Bytes(), &respBody) == nil {
						redactSensitiveFields(respBody, sensitiveFields)
					}
				}
			}

			status := blw.statusCode
			level := zerolog.InfoLevel
			switch {
			case status >= 500:
				level = zerolog.ErrorLevel
			case status >= 400:
				level = zerolog.WarnLevel
			}

			e := zlog.WithLevel(level).Ctx(c.Request().Context()).
				Str("method", method).
				Str("path", path).
				Int("status_code", status).
				Dur("duration", duration)

			if err != nil {
				e.Str("error", err.Error())
			}

			if respBody != nil {
				e.Any("response_body", truncateBodyLog(respBody, maxLogBodySize))
			}
			if reqBody != nil {
				e.Any("request_body", truncateBodyLog(reqBody, maxLogBodySize))
			}
			if len(reqQueryParams) > 0 {
				e.Any("query_parameters", reqQueryParams)
			}

			errVal := c.Get(errKeyValue)
			if errVal != nil {
				if errInCtx, ok := errVal.(string); ok {
					e.Str("error", errInCtx)
				}
			}

			e.Msg(fmt.Sprintf("HTTP Request: %s", key))
			// status code yang benar

			return err
		}
	}
}
