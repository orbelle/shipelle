//go:build !windows

package cli

import (
	"errors"
	"os"
	"syscall"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

func TestTokenSourceReadsTheSignInsOnce(t *testing.T) {
	const server = "https://shipelle.example.com"
	base := t.TempDir()
	path := auth.CredentialsPath(base)
	if err := os.MkdirAll(auth.ConfigDir(base), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip(err)
	}
	signedIn := `{"servers":{"` + server + `":{"access_token":"a","refresh_token":"r"}}}`
	reads := make(chan int, 1)
	stop := make(chan struct{})
	go func() {
		served := 0
		for _, text := range []string{`{}`, `{}`, signedIn, signedIn} {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				break
			}
			select {
			case <-stop:
				f.Close()
				reads <- served
				return
			default:
			}
			_, _ = f.WriteString(text)
			err = errors.Join(syscall.Mkfifo(path+".next", 0o600), os.Rename(path+".next", path))
			f.Close()
			if err != nil {
				t.Error(err)
				break
			}
			served++
		}
		reads <- served
	}()
	d := deps{getenv: func(string) string { return "" }, configDir: func() (string, error) { return base, nil }}
	ts, err := d.tokenSource(environment{server: server})
	close(stop)
	release, openErr := os.OpenFile(path, os.O_RDWR, 0)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer release.Close()
	if ts != nil || !errors.Is(err, auth.ErrSignedOut) {
		t.Fatalf("token source %v, error %v", ts, err)
	}
	if n := <-reads; n != 1 {
		t.Fatalf("the sign-ins were read %d times", n)
	}
}
