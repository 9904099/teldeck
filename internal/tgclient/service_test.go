package tgclient

import (
	"testing"
	"time"
)

func TestQRTokenDoesNotOverwriteAnotherAuthenticationState(t *testing.T) {
	expires := time.Now().Add(time.Minute)
	for _, status := range []string{"code_required", "password_required", "authorized"} {
		t.Run(status, func(t *testing.T) {
			r := &runner{state: State{Status: status}}
			r.setQRToken("tg://login", expires)
			got := r.snapshot()
			if got.Status != status || got.QRURL != "" || !got.QRExpires.IsZero() {
				t.Fatalf("state overwritten by stale QR callback: %+v", got)
			}
		})
	}
}

func TestQRTokenUpdatesWaitingScanState(t *testing.T) {
	expires := time.Now().Add(time.Minute).UTC()
	r := &runner{state: State{Status: "waiting_scan"}}
	r.setQRToken("tg://login", expires)
	got := r.snapshot()
	if got.Status != "waiting_scan" || got.QRURL != "tg://login" || !got.QRExpires.Equal(expires) {
		t.Fatalf("state = %+v", got)
	}
}
