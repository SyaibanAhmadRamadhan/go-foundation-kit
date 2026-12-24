package echox

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/apperror"
	"github.com/labstack/echo/v5"
)

func TestErrorResponseUsesStoredStack(t *testing.T) {
	appErr := &apperror.Error{
		Code:          apperror.CodeBadRequest,
		Message:       "internal detail",
		PublicMessage: "invalid request",
		Stack:         "  example/service.Run\n    service.go:42\n  runtime.goexit\n    asm.s:1\n",
	}
	for _, tc := range []struct {
		name        string
		err         error
		debug       bool
		status      int
		wantMessage string
		wantStack   []string
		wantLog     string
	}{
		{"app error in debug", appErr, true, 400, "invalid request",
			[]string{"example/service.Run", "service.go:42"}, "internal detail\n\nStack trace:\n  example/service.Run\n    service.go:42\n"},
		{"app error in production", appErr, false, 400, "invalid request",
			nil, "internal detail\n\nStack trace:\n  example/service.Run\n    service.go:42\n"},
		{"ordinary error in debug", errors.New("private failure"), true, 500, "Internal server error",
			[]string{}, "private failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			ctx := echo.New().NewContext(req, rec)
			helper := NewEchoxHelper("message", "errors", 0, tc.debug)
			if err := helper.ErrorResponse(ctx, tc.err); err != nil {
				t.Fatal(err)
			}
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d", rec.Code, tc.status)
			}
			var body struct {
				Message string   `json:"message"`
				Stack   []string `json:"stack"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Message != tc.wantMessage || !slices.Equal(body.Stack, tc.wantStack) ||
				(body.Stack == nil) != (tc.wantStack == nil) {
				t.Errorf("unexpected response: %s", strings.TrimSpace(rec.Body.String()))
			}
			if got := ctx.Get(errKeyValue); got != tc.wantLog {
				t.Errorf("logged error = %q, want %q", got, tc.wantLog)
			}
		})
	}
}
