package main

import (
	"os"
	"strings"
	"testing"
)

func TestImageCarriesTheCABundle(t *testing.T) {
	text, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(text), "\n")
	last := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(line)), "FROM ") {
			last = i
		}
	}
	if last < 0 {
		t.Fatal("the Dockerfile has no FROM")
	}
	for _, line := range lines[last+1:] {
		fields := strings.Fields(line)
		if len(fields) >= 3 && strings.EqualFold(fields[0], "COPY") && strings.HasSuffix(fields[len(fields)-1], "/etc/ssl/certs/ca-certificates.crt") {
			return
		}
	}
	t.Fatal("the final image stage has no CA bundle: copy /etc/ssl/certs/ca-certificates.crt from the build stage, or HTTPS calls fail with x509: certificate signed by unknown authority")
}
