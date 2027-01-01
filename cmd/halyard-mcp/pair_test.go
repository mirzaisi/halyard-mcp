package main

import (
	"strings"
	"testing"
)

// The terminal QR is drawn from blocks only; the code text itself is never printed.
func TestPrintQRShowsNoCodeText(t *testing.T) {
	var b strings.Builder
	if err := printQR(&b, "2@SECRETQRCODEFORTESTS,abc"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.Contains(out, "SECRET") || strings.Count(out, "\n") < 21 {
		t.Fatalf("unexpected QR output (%d lines)", strings.Count(out, "\n"))
	}
	if strings.Trim(strings.NewReplacer("\x1b[47m", "", "\x1b[40m", "", "\x1b[0m", "").Replace(out), " \n") != "" {
		t.Fatal("QR output holds more than blocks")
	}
}
