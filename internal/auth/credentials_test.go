package auth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSaveWritesMode0600(t *testing.T) {
	path := CredentialsPath(t.TempDir())
	if filepath.Base(path) != "credentials.json" || filepath.Base(filepath.Dir(path)) != "shipelle" {
		t.Fatalf("path %s", path)
	}
	for _, c := range []Credentials{{AccessToken: "a1", RefreshToken: "r1", Email: "dev@example.com"}, {AccessToken: "a2", RefreshToken: "r2"}} {
		if err := SaveCredentials(path, alphaServer, c); err != nil {
			t.Fatal(err)
		}
		got, err := LoadCredentials(path, alphaServer)
		if err != nil || got != c {
			t.Fatalf("load %+v %v", got, err)
		}
		if runtime.GOOS == "windows" {
			continue
		}
		st, _ := os.Stat(path)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("file mode %v", st.Mode().Perm())
		}
		dir, _ := os.Stat(filepath.Dir(path))
		if dir.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode %v", dir.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("left behind %v", entries)
	}
}

func TestLoadMissingIsSignedOut(t *testing.T) {
	if _, err := LoadCredentials(CredentialsPath(t.TempDir()), alphaServer); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("err %v", err)
	}
	path := CredentialsPath(t.TempDir())
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, []byte("{"), 0o600)
	if _, err := LoadCredentials(path, alphaServer); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("unreadable file: %v", err)
	}
}

func TestRemoveCredentials(t *testing.T) {
	path := CredentialsPath(t.TempDir())
	if err := SaveCredentials(path, alphaServer, Credentials{AccessToken: "a", RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	removed, err := RemoveCredentials(path, alphaServer)
	if err != nil || !removed {
		t.Fatalf("remove %v %v", removed, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file still there: %v", err)
	}
	removed, err = RemoveCredentials(path, alphaServer)
	if err != nil || removed {
		t.Fatalf("second remove %v %v", removed, err)
	}
}

func TestCredentialsFileKeepsEverythingItHolds(t *testing.T) {
	const betaServer = "https://beta.example.com"
	path := filepath.Join(t.TempDir(), CredentialsFile)
	if err := os.WriteFile(path, []byte(`{"note":"keep","servers":{"`+alphaServer+`":{"access_token":"a1","refresh_token":"r1","email":"dev@example.com"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCredentials(path, betaServer); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("alpha's sign-in was given to beta: %v", err)
	}
	if err := SaveCredentials(path, betaServer, Credentials{AccessToken: "b1", RefreshToken: "q1"}); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadCredentials(path, alphaServer); err != nil || c.RefreshToken != "r1" || c.Email != "dev@example.com" {
		t.Fatalf("alpha's sign-in after another was added: %v", err)
	}
	if err := SaveCredentials(path, alphaServer, Credentials{AccessToken: "a2", RefreshToken: "r2"}); err != nil {
		t.Fatal(err)
	}
	var file struct {
		Note    string
		Servers map[string]Credentials
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &file) != nil {
		t.Fatal(err)
	}
	if file.Note != "keep" || len(file.Servers) != 2 || file.Servers[alphaServer].RefreshToken != "r2" || file.Servers[betaServer].RefreshToken != "q1" {
		t.Fatalf("the file holds servers %d, note %q", len(file.Servers), file.Note)
	}
	if removed, err := RemoveCredentials(path, betaServer); !removed || err != nil {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if c, err := LoadCredentials(path, alphaServer); err != nil || c.RefreshToken != "r2" {
		t.Fatalf("alpha after beta was removed: %v", err)
	}
}

func TestASignInThatNamesNoServerIsNotOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), CredentialsFile)
	if err := SaveCredentials(path, "", Credentials{AccessToken: "a", RefreshToken: "r"}); err == nil {
		t.Fatal("a sign-in was kept for no server")
	}
	if err := os.WriteFile(path, []byte(`{"access_token":"a","refresh_token":"r"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, server := range []string{"", alphaServer} {
		if _, err := LoadCredentials(path, server); !errors.Is(err, ErrSignedOut) {
			t.Fatalf("a sign-in with no server was given to %q: %v", server, err)
		}
	}
}
