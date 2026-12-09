package telemetry

import (
	"fmt"
	"log/slog"
	"os"
	"unicode/utf8"
)

// ContentEnabled reports whether TERRIER_LOG_CONTENT=1: only then do titles,
// URLs, bodies, paths and error messages go into the log. It is for debugging
// on one's own machine; by default the log carries IDs, kinds, counts and
// lengths only.
func ContentEnabled() bool { return os.Getenv("TERRIER_LOG_CONTENT") == "1" }

// Content is an attribute that may hold personal text (a title, a URL, a body,
// a path). Without TERRIER_LOG_CONTENT=1 only its length (in characters) is
// logged, as "<key>.length".
func Content(key, value string) slog.Attr {
	if ContentEnabled() {
		return slog.String(key, value)
	}
	return slog.Int(key+".length", utf8.RuneCountInString(value))
}

// Err describes an error without leaking its message (messages carry paths and
// URLs): "error.type" always, "error.message" only with TERRIER_LOG_CONTENT=1.
// Never pass a raw error as an attribute value: the slog bridge records its
// message.
func Err(err error) slog.Attr {
	if err == nil {
		return slog.Group("")
	}
	attrs := []any{slog.String("error.type", fmt.Sprintf("%T", err))}
	if ContentEnabled() {
		attrs = append(attrs, slog.String("error.message", err.Error()))
	}
	return slog.Group("", attrs...)
}
