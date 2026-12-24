package apperror_test

import (
	"strings"
	"testing"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/apperror"
)

func TestWithStackFiltersBeforeFormatting(t *testing.T) {
	err := apperror.Unknown("test error", apperror.WithStack())
	appErr, ok := apperror.As(err)
	if !ok {
		t.Fatal("expected an application error")
	}
	if !strings.Contains(appErr.Stack, "TestWithStackFiltersBeforeFormatting") ||
		strings.Contains(appErr.Stack, "/apperror.") ||
		strings.Contains(appErr.Stack, "runtime.goexit") {
		t.Fatalf("unexpected captured stack:\n%s", appErr.Stack)
	}
	if got := appErr.PrettyErrorStack(); got != appErr.Stack {
		t.Errorf("filtered stack changed on read:\n%s", got)
	}

	appErr.Stack = "  example/service.Run\n    service.go:42\n  runtime.goexit\n    asm.s:1\n"
	if got, want := appErr.PrettyErrorStack(), "  example/service.Run\n    service.go:42\n"; got != want {
		t.Errorf("manually supplied stack = %q, want %q", got, want)
	}
}

func TestSetErrorStackSkipPackages(t *testing.T) {
	t.Cleanup(func() { apperror.SetErrorStackSkipPackages(nil) })

	filters := []string{"TestSetErrorStackSkipPackages"}
	apperror.SetErrorStackSkipPackages(filters)
	filters[0] = "unrelated"

	filtered, _ := apperror.As(apperror.Unknown("test error", apperror.WithStack()))
	if strings.Contains(filtered.Stack, "TestSetErrorStackSkipPackages") {
		t.Fatalf("expected custom filter to remove the test frame:\n%s", filtered.Stack)
	}

	apperror.SetErrorStackSkipPackages([]string{})
	unfiltered, _ := apperror.As(apperror.Unknown("test error", apperror.WithStack()))
	if !strings.Contains(unfiltered.Stack, "TestSetErrorStackSkipPackages") ||
		strings.Contains(unfiltered.Stack, "runtime.goexit") {
		t.Fatalf("expected the test frame but no runtime frames:\n%s", unfiltered.Stack)
	}
	if got := filtered.PrettyErrorStack(); got != filtered.Stack {
		t.Errorf("existing stack was reformatted after changing filters:\n%s", got)
	}

	apperror.SetErrorStackSkipPackages(nil)
	reset, _ := apperror.As(apperror.Unknown("test error", apperror.WithStack()))
	if !strings.Contains(reset.Stack, "TestSetErrorStackSkipPackages") ||
		strings.Contains(reset.Stack, "/apperror.") {
		t.Fatalf("expected default filters after reset:\n%s", reset.Stack)
	}
}
