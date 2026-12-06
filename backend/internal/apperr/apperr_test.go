package apperr

import (
	"errors"
	"net/http"
	"testing"
)

func TestHTTPStatusMapping(t *testing.T) {
	cases := map[Kind]int{
		KindBadRequest: http.StatusBadRequest,
		KindUnauthorized: http.StatusUnauthorized,
		KindForbidden: http.StatusForbidden,
		KindNotFound: http.StatusNotFound,
		KindConflict: http.StatusConflict,
		KindRateLimited: http.StatusTooManyRequests,
		KindMethodNotAllowed: http.StatusMethodNotAllowed,
		KindUpstream: http.StatusBadGateway,
		KindInternal: http.StatusInternalServerError,
	}
	for kind, want := range cases {
		if got := New(kind, "x", "y").HTTPStatus(); got != want {
			t.Errorf("kind %q -> %d, want %d", kind, got, want)
		}
	}
}

func TestFromKeepsTypedErrorsAndWrapsUnknown(t *testing.T) {
	typed := NotFound("nope", "missing")
	if From(typed) != typed {
		t.Fatal("typed error must be returned as-is")
	}
	plain := errors.New("disk on fire")
	e := From(plain)
	if e.Kind != KindInternal || e.HTTPStatus() != http.StatusInternalServerError {
		t.Fatalf("unknown errors must become internal: %+v", e)
	}
	if !errors.Is(e, plain) || e.Message == plain.Error() {
		t.Fatal("cause must be preserved for logging but hidden from the client message")
	}
	if !KindOf(Conflict("c", "m"), KindConflict) {
		t.Fatal("KindOf must recognise the wrapped kind")
	}
}
