package echox

import (
	"net/http"
	"strings"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/apperror"
	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability"
	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/rs/zerolog"
	zlog "github.com/rs/zerolog/log"
)

const requestErrorKey = "echox.request-error"

// SetRequestError records the cause for the access log when a handler writes its own error response.
func SetRequestError(c *echo.Context, err error) {
	c.Set(requestErrorKey, err)
}

func requestID(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		req := c.Request()
		id := req.Header.Get(echo.HeaderXRequestID)
		if id == "" {
			id = req.Header.Get("X-Correlation-ID")
		}
		if id == "" {
			id = uuid.NewString()
		}

		ctx := observability.SetRequestID(req.Context(), id)
		c.SetRequest(req.WithContext(ctx))
		c.Response().Header().Set(echo.HeaderXRequestID, id)
		return next(c)
	}
}

func accessLog(conf Config) echo.MiddlewareFunc {
	sensitiveFields := make(map[string]struct{}, len(conf.SensitiveFields))
	for key := range conf.SensitiveFields {
		sensitiveFields[strings.ToLower(key)] = struct{}{}
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			req := c.Request()

			path := c.Path()
			key := req.Method + ":" + path
			if _, skip := conf.SkipLoggingPaths[key]; skip {
				return next(c)
			}

			options := bodyLogOptions(conf, key)
			reqCapture := captureRequestBody(req, options)
			respCapture := captureResponseBody(c, options)
			if respCapture != nil {
				defer respCapture.restore()
			}

			started := time.Now()
			err := next(c)
			if err != nil {
				// Let the configured handler write the final status before logging.
				c.Echo().HTTPErrorHandler(c, err)
			}
			duration := time.Since(started)

			_, status := echo.ResolveResponseStatus(c.Response(), nil)
			level := zerolog.InfoLevel
			switch {
			case status >= http.StatusInternalServerError:
				level = zerolog.ErrorLevel
			case status >= http.StatusBadRequest:
				level = zerolog.WarnLevel
			}
			event := zlog.WithLevel(level).Ctx(c.Request().Context()).
				Str("method", req.Method).
				Str("path", path).
				Int("status_code", status).
				Dur("duration", duration)

			if requestErr, _ := c.Get(requestErrorKey).(error); requestErr != nil {
				if appErr, ok := apperror.As(requestErr); ok {
					event.Str("error", appErr.Message)
					if appErr.Stack != "" {
						event.Str("stack", appErr.Stack)
					}
				} else {
					event.Str("error", requestErr.Error())
				}
			} else if message, _ := c.Get(errKeyValue).(string); message != "" {
				event.Str("error", message)
			} else if err != nil {
				event.Str("error", err.Error())
			}

			if reqCapture != nil {
				if body := reqCapture.json(sensitiveFields); body != nil {
					event.Any("request_body", body)
				}
			}
			if respCapture != nil {
				if body := respCapture.json(sensitiveFields); body != nil {
					event.Any("response_body", body)
				}
			}

			event.Msg("HTTP Request: " + key)
			// Echo would invoke HTTPErrorHandler again if we returned err.
			return nil
		}
	}
}
