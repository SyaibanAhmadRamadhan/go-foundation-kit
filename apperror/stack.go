package apperror

import (
	"bytes"
	"fmt"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
)

var defaultErrorStackSkipPkgs = [...]string{
	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/apperror.",
	"github.com/labstack/echo/v5",
	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/http/server",
	"net/http.serverHandler.ServeHTTP",
	"net/http.(*conn).serve",
}

var (
	errorStackSkipPkgsMu sync.RWMutex
	errorStackSkipPkgs   = defaultErrorStackSkipPkgs[:]
)

// SetErrorStackSkipPackages replaces the global substring filters for stack
// frame function names. Pass nil to restore the defaults, or an empty non-nil
// slice to skip only runtime frames.
//
// Prefer setting this once at startup. Changing it concurrently is safe, but
// the new filters only apply to future captures and to manually supplied stacks
// when they are formatted. Previously filtered stacks are not rebuilt.
func SetErrorStackSkipPackages(pkgs []string) {
	filters := defaultErrorStackSkipPkgs[:]
	if pkgs != nil {
		filters = slices.Clone(pkgs)
	}

	errorStackSkipPkgsMu.Lock()
	errorStackSkipPkgs = filters
	errorStackSkipPkgsMu.Unlock()
}

func getErrorStackSkipPackages() []string {
	errorStackSkipPkgsMu.RLock()
	filters := errorStackSkipPkgs
	errorStackSkipPkgsMu.RUnlock()
	return filters
}

func buildStack(skip int, skipPkgs []string) string {
	var pcs [64]uintptr
	n := runtime.Callers(skip, pcs[:])
	if n == 0 {
		return ""
	}

	var b strings.Builder
	var line [20]byte
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		if skipPkgs == nil || !shouldSkipStackFrame(frame.Function, skipPkgs) {
			b.WriteString("  ")
			b.WriteString(frame.Function)
			b.WriteString("\n    ")
			b.WriteString(filepath.Base(frame.File))
			b.WriteByte(':')
			b.Write(strconv.AppendInt(line[:0], int64(frame.Line), 10))
			b.WriteByte('\n')
		}
		if !more {
			break
		}
	}
	return b.String()
}

func Pretty() string {
	raw := debug.Stack()
	lines := bytes.Split(raw, []byte("\n"))

	var out []string
	for i := range lines {
		line := string(lines[i])

		// skip runtime & empty noise
		if line == "" ||
			strings.Contains(line, "runtime/debug.Stack") ||
			strings.Contains(line, "runtime/panic.go") {
			continue
		}

		// function line
		if !strings.HasPrefix(line, "\t") && strings.Contains(line, "(") {
			out = append(out, "  "+line)
			continue
		}

		// file:line
		if strings.HasPrefix(line, "\t") {
			parts := strings.Fields(line)
			if len(parts) > 0 {
				file := filepath.Base(parts[0])
				out = append(out, "    "+file)
			}
		}
	}

	return strings.Join(out, "\n")
}

func PrettyStack(skipPkgs []string, existingStack string) string {
	const depth = 32

	pcs := make([]uintptr, depth)
	n := runtime.Callers(3, pcs) // skip runtime + wrapper awal
	frames := runtime.CallersFrames(pcs[:n])

	var b strings.Builder
Outer:
	for {
		f, more := frames.Next()

		// skip runtime
		if strings.HasPrefix(f.Function, "runtime.") {
			if !more {
				break
			}
			continue
		}

		// skip internal package
		for _, v := range skipPkgs {
			if strings.Contains(f.Function, v) {
				if !more {
					break Outer
				}
				continue Outer
			}
		}

		fmt.Fprintf(&b, "  %s\n    %s:%d\n",
			f.Function,
			filepath.Base(f.File),
			f.Line,
		)

		if !more {
			break
		}
	}

	newStack := strings.TrimSpace(b.String())
	oldStack := strings.TrimSpace(existingStack)
	if newStack == "" {
		return oldStack
	}
	if oldStack == "" {
		return newStack + "\n"
	}

	// dedup: jangan ulang stack yang sama
	if newStack == oldStack {
		return existingStack
	}

	return newStack + "\n"
}

func PrettyExistingStack(skipPkgs []string, existingStack string) string {
	existingStack = strings.TrimSpace(existingStack)
	if existingStack == "" {
		return ""
	}

	// normalize: split, trim, buang empty
	raw := strings.Split(existingStack, "\n")
	lines := make([]string, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		lines = append(lines, s)
	}

	var b strings.Builder

	// parse in pairs: [func, file]
	for i := 0; i < len(lines); {
		fn := lines[i]
		file := ""
		if i+1 < len(lines) {
			file = lines[i+1]
		}

		// heuristik: kalau "file" ternyata bukan file:line, tetap treat sebagai func saja
		isFileLine := file != "" && (strings.Contains(file, ".go:") || strings.Contains(file, ":"))
		if !isFileLine {
			// single line frame (fallback)
			if !shouldSkipStackFrame(fn, skipPkgs) {
				b.WriteString("  ")
				b.WriteString(fn)
				b.WriteString("\n")
			}
			i++
			continue
		}

		// normal pair
		if !shouldSkipStackFrame(fn, skipPkgs) {
			b.WriteString("  ")
			b.WriteString(fn)
			b.WriteString("\n    ")
			b.WriteString(file)
			b.WriteString("\n")
		}

		i += 2
	}

	return b.String()
}

func shouldSkipStackFrame(fn string, skipPkgs []string) bool {
	if fn == "" || strings.HasPrefix(fn, "runtime.") {
		return true
	}
	for _, pkg := range skipPkgs {
		if pkg = strings.TrimSpace(pkg); pkg != "" && strings.Contains(fn, pkg) {
			return true
		}
	}
	return false
}
