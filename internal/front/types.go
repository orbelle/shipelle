package front

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/dashpb"
)

var (
	ErrNoVerifiedEmail = errors.New("clerk: no verified email")
	ErrImpersonated    = errors.New("clerk: an impersonation")
	ErrNoClerkSecret   = errors.New("the dashboard has no Clerk client secret to seal its sessions with")
)

type Identity struct {
	UserID, Email, SessionID, RefreshToken string
	Expires                                time.Time
}

type SignIn interface {
	AuthURL(ctx context.Context, state, verifier, redirectURI string) (string, error)
	Authenticate(ctx context.Context, code, verifier, redirectURI string) (Identity, error)
	Refresh(ctx context.Context, refreshToken string) (Identity, error)
	Revoke(ctx context.Context, refreshToken string) error
}

func inDomain(email, domain string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndex(email, "@")
	return at > 0 && domain != "" && email[at+1:] == strings.ToLower(domain)
}

type App struct {
	Name          string
	Image         string
	Revision      string
	Health        string
	Replicas      int
	URL           string
	URLs          []string
	Access        string
	Status        string
	Protected     bool
	ProtectedBy   string
	Tags          map[string]string
	Provisioning  string
	RevisionState string
	Sandbox       bool
	Outside       bool
}

type Revision struct {
	Name     string
	Active   bool
	Traffic  int
	Health   string
	State    string
	Replicas int
	Created  time.Time
}

type Status struct {
	Name        string
	Image       string
	URLs        []string
	Access      string
	Protected   bool
	ProtectedBy string
	Running     string
	LastDeploy  time.Time
	Revisions   []Revision
}

type Line struct {
	Time     time.Time
	Revision string
	Stream   string
	Line     string
}

func fromMs(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func appOf(a *dashpb.App) App {
	return App{
		Name: a.GetName(), Image: a.GetImage(), Revision: a.GetRevision(), Health: a.GetHealth(), Replicas: int(a.GetReplicas()),
		URL: a.GetUrl(), URLs: a.GetUrls(), Access: a.GetAccess(), Status: a.GetStatus(), Protected: a.GetProtected(), ProtectedBy: a.GetProtectedBy(),
		Tags: a.GetTags(), Provisioning: a.GetProvisioning(), RevisionState: a.GetRevisionState(),
	}
}

func statusOf(d *dashpb.AppDetail) Status {
	a := d.GetApp()
	st := Status{Name: a.GetName(), Image: a.GetImage(), URLs: a.GetUrls(), Access: a.GetAccess(), Protected: a.GetProtected(), ProtectedBy: a.GetProtectedBy(), Running: a.GetStatus(), LastDeploy: fromMs(d.GetLastDeployUnixMs())}
	for _, r := range d.GetRevisions() {
		st.Revisions = append(st.Revisions, Revision{Name: r.GetName(), Active: r.GetActive(), Traffic: int(r.GetTraffic()), Health: r.GetHealth(), State: r.GetState(), Replicas: int(r.GetReplicas()), Created: fromMs(r.GetCreatedUnixMs())})
	}
	return st
}

const (
	AgentKeyMinLength = 32
	agentShown        = "agent (read-only key)"
	deployTokenPrefix = "shipelledt_"
)

type AgentKey struct {
	digest [sha256.Size]byte
	on     bool
}

func NewAgentKey(value string) AgentKey {
	value = strings.TrimSpace(value)
	if len(value) < AgentKeyMinLength {
		return AgentKey{}
	}
	return AgentKey{digest: sha256.Sum256([]byte(value)), on: true}
}

func (k AgentKey) On() bool { return k.on }

func (k AgentKey) Admits(header string) bool {
	raw, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || raw == "" || !k.on || strings.HasPrefix(raw, deployTokenPrefix) {
		return false
	}
	got := sha256.Sum256([]byte(raw))
	return subtle.ConstantTimeCompare(got[:], k.digest[:]) == 1
}

type DistFile struct {
	Name   string
	SHA256 string
	URL    string
}

type InstallPanel struct {
	Version string
	Command string
	Files   []DistFile
	Sums    string
}
