package server

import (
	"path/filepath"
	"testing"
)

func TestOneTimeTicket(t *testing.T) {
	u := newWebUI(filepath.Join(t.TempDir(), "webui.json"))
	tok := u.newOneTimeToken()
	if tok == "" {
		t.Fatal("empty ticket")
	}
	if !u.consumeOneTimeToken(tok) {
		t.Fatal("first consume should succeed")
	}
	if u.consumeOneTimeToken(tok) {
		t.Fatal("ticket replay must fail (one-time)")
	}
	if u.consumeOneTimeToken("") {
		t.Fatal("empty ticket must fail")
	}
}
