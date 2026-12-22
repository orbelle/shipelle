package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/orbelle/shipelle/internal/userfile"
)

const refreshBefore = time.Minute

type Credentials struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	Email        string `json:"email,omitempty"`
	Expires      int64  `json:"expires,omitempty"`
	Issuer       string `json:"issuer,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
}

const (
	CredentialsFile = "credentials.json"
	ConfigDirName   = "shipelle"
	serversKey      = "servers"
)

func ConfigDir(configDir string) string {
	return filepath.Join(configDir, ConfigDirName)
}

func CredentialsPath(configDir string) string {
	return filepath.Join(ConfigDir(configDir), CredentialsFile)
}

type credentialsFile struct {
	fields  map[string]json.RawMessage
	servers map[string]json.RawMessage
}

func parseCredentials(b []byte) (credentialsFile, error) {
	f := credentialsFile{fields: map[string]json.RawMessage{}, servers: map[string]json.RawMessage{}}
	if len(b) == 0 {
		return f, nil
	}
	if err := json.Unmarshal(b, &f.fields); err != nil {
		return credentialsFile{}, err
	}
	if raw, ok := f.fields[serversKey]; ok {
		if err := json.Unmarshal(raw, &f.servers); err != nil {
			return credentialsFile{}, err
		}
	}
	if f.fields == nil || f.servers == nil {
		return credentialsFile{}, errors.New("null in place of an object")
	}
	return f, nil
}

func (f credentialsFile) bytes() ([]byte, error) {
	delete(f.fields, serversKey)
	if len(f.servers) > 0 {
		raw, err := json.Marshal(f.servers)
		if err != nil {
			return nil, err
		}
		f.fields[serversKey] = raw
	}
	if len(f.fields) == 0 {
		return nil, nil
	}
	return json.MarshalIndent(f.fields, "", "  ")
}

func SaveCredentials(path, server string, c Credentials) error {
	if server == "" {
		return errors.New("a sign-in belongs to a shipelle server, and none was named")
	}
	return userfile.Update(path, func(old []byte) ([]byte, error) {
		f, err := parseCredentials(old)
		if err != nil {
			f, _ = parseCredentials(nil)
		}
		raw, err := json.Marshal(c)
		if err != nil {
			return nil, err
		}
		f.servers[server] = raw
		return f.bytes()
	})
}

func LoadCredentials(path, server string) (Credentials, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Credentials{}, ErrSignedOut
	}
	if err != nil {
		return Credentials{}, err
	}
	f, err := parseCredentials(b)
	if err != nil {
		return Credentials{}, fmt.Errorf("%w (%s is unreadable)", ErrSignedOut, path)
	}
	raw, found := f.servers[server]
	if !found {
		return Credentials{}, ErrSignedOut
	}
	var c Credentials
	if json.Unmarshal(raw, &c) != nil || c.RefreshToken == "" {
		return Credentials{}, fmt.Errorf("%w (%s is unreadable)", ErrSignedOut, path)
	}
	return c, nil
}

func RemoveCredentials(path, server string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	removed := false
	err := userfile.Update(path, func(old []byte) ([]byte, error) {
		f, err := parseCredentials(old)
		if err != nil {
			removed = true
			return nil, nil
		}
		_, removed = f.servers[server]
		delete(f.servers, server)
		return f.bytes()
	})
	return removed && err == nil, err
}

type Stored struct {
	Path   string
	Server string
	Env    string
	Clerk  Clerk
	Now    func() time.Time
}

func (s Stored) Token(ctx context.Context) (string, error) {
	c, err := LoadCredentials(s.Path, s.Server)
	if err != nil {
		return "", SignedOut(s.Env, err)
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	exp := Expiry(c.AccessToken)
	if exp.IsZero() && c.Expires > 0 {
		exp = time.Unix(c.Expires, 0)
	}
	if !exp.IsZero() && now().Add(refreshBefore).Before(exp) {
		return c.AccessToken, nil
	}
	t, err := s.Clerk.For(c).Refresh(ctx, c.RefreshToken)
	if err != nil {
		return "", SignedOut(s.Env, err)
	}
	c.AccessToken, c.RefreshToken, c.Expires = t.AccessToken, t.RefreshToken, ExpiresAt(now(), t.ExpiresIn)
	if e := t.Email(); e != "" {
		c.Email = e
	}
	if err := SaveCredentials(s.Path, s.Server, c); err != nil {
		return "", fmt.Errorf("saving the refreshed sign-in: %w", err)
	}
	return c.AccessToken, nil
}

func ExpiresAt(now time.Time, expiresIn int) int64 {
	if expiresIn <= 0 {
		return 0
	}
	return now.Add(time.Duration(expiresIn) * time.Second).Unix()
}

func (k Clerk) For(c Credentials) Clerk {
	if c.Issuer != "" {
		k.Issuer = c.Issuer
	}
	if c.ClientID != "" {
		k.ClientID = c.ClientID
	}
	return k
}
