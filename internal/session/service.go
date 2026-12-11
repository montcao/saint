package session

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/montcao/saint/internal/claudeimage"
	"github.com/montcao/saint/internal/credential"
	"github.com/montcao/saint/internal/sandbox"
	"github.com/montcao/saint/internal/store"
)

type CreateRequest struct {
	// RequiredAuth is empty for interactive preference, or key/subscription.
	RequiredAuth string
	// Clean excludes inherited host configuration, git identity and skills.
	// Explicit Skills may still select reviewed named skills.
	Clean    bool
	Name     string
	Repos    []sandbox.Repo
	Runtime  sandbox.Runtime
	Prompt   string
	Resume   bool
	MemoryGB int
	CPUs     int

	// Credential names which credential this session should carry, using the
	// same specs as ~/.saint/config.json. Empty means the configured default.
	Credential string

	// SkipPermissions runs the agent without its approval prompts.
	SkipPermissions bool

	// Skills: nil inherits defaults (unless Clean); a non-nil empty slice selects none.
	Skills []string
}

type Service struct {
	// CheckProxyPolicy requires a compatible proxy before constrained launch.
	CheckProxyPolicy func(context.Context) error
	// ProviderCredentials resolves the same provider key source as the proxy.
	ProviderCredentials func(store.Config, sandbox.Runtime) (credential.Source, error)
	Store               *store.Store
	Sandbox             sandbox.Sandbox
	Workdir             string
	Now                 func() time.Time

	// Credentials resolves a credential spec to a source. Nil means no
	// subscription is available and every session falls back to key mode
	// rather than failing.
	Credentials func(spec string) (credential.Source, error)

	// Logf reports non-fatal decisions, such as falling back from subscription
	// billing to API billing.
	Logf func(string, ...any)

	// HostClaudeDir is the user's Claude Code configuration directory. Empty
	// means ~/.claude under the store's home.
	HostClaudeDir string

	// GitIdentity returns the user's git name and email for the guest's
	// commits. Nil leaves the guest without one.
	GitIdentity func() (name, email string)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) Create(ctx context.Context, req CreateRequest) (store.Session, error) {
	if s.Store == nil || s.Sandbox == nil {
		return store.Session{}, errors.New("service is not configured")
	}

	cfg, err := s.Store.EnsureConfig()
	if err != nil {
		return store.Session{}, err
	}

	repos, err := s.normalizeRepos(req.Repos)
	if err != nil {
		return store.Session{}, err
	}

	skillNames := req.Skills
	if skillNames == nil && !req.Clean {
		skillNames = cfg.DefaultSkillsOrEmpty()
	}
	skillMounts, err := s.resolveSelectedSkills(cfg, skillNames, req.Constrained())
	if err != nil {
		return store.Session{}, err
	}

	rt := req.Runtime
	if rt == "" {
		rt = cfg.DefaultRuntime
	}
	if rt == "" {
		rt = sandbox.RuntimeClaude
	}

	if err := req.validate(); err != nil {
		return store.Session{}, err
	}
	auth, err := s.chooseAuth(ctx, cfg, rt, req.Credential, req.RequiredAuth)
	if err != nil {
		return store.Session{}, err
	}
	shareConfig := cfg.ShareClaudeConfig && !req.Clean
	if req.Constrained() {
		if err := s.validateStateIsolation(repos); err != nil {
			return store.Session{}, err
		}
	}

	var image claudeimage.Selection
	if rt == sandbox.RuntimeClaude {
		preparer, ok := s.Sandbox.(interface {
			PrepareClaude(context.Context) (claudeimage.Selection, error)
		})
		if !ok {
			return store.Session{}, errors.New("sandbox cannot prepare an exact Claude image")
		}
		{
			image, err = preparer.PrepareClaude(ctx)
			if err != nil {
				return store.Session{}, err
			}
			if !claudeimage.ValidDigest(image.Digest) || !claudeimage.ValidSelection(image.Version, image.Architecture, image.Recipe, image.Image) {
				return store.Session{}, errors.New("invalid Claude image selection")
			}
		}
	}

	cpus := req.CPUs
	if cpus <= 0 {
		cpus = cfg.DefaultCPUs
	}
	if cpus <= 0 {
		cpus = 2
	}

	memoryGB := req.MemoryGB
	if memoryGB <= 0 {
		memoryGB = cfg.DefaultMemoryGB
	}
	if memoryGB <= 0 {
		memoryGB = 2
	}

	id, err := newSessionID()
	if err != nil {
		return store.Session{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(repos[0].Path)
	}

	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}

	session := store.Session{
		ID:                   id,
		AgentVersion:         image.Version,
		ImageDigest:          image.Digest,
		Image:                image.Image,
		ImageRecipe:          image.Recipe,
		GuestArchitecture:    image.Architecture,
		HostClaudeExecutable: image.HostExecutable,
		Name:                 name,
		Repos:                repos,
		Runtime:              rt,
		MemoryGB:             memoryGB,
		CPUs:                 cpus,
		CreatedAt:            now,
		LastRunAt:            now,

		SkipPermissions: req.SkipPermissions,
		Direct:          true,
	}

	sessionDir, err := s.Store.EnsureSessionDir(session.ID)
	if err != nil {
		return store.Session{}, err
	}

	// The guest needs a credential for the local proxy before it starts. The
	// token also lands in the session dir, which is mounted at /saint.
	proxyToken, err := s.Store.EnsureProxyToken(session.ID)
	if err != nil {
		_ = os.RemoveAll(sessionDir)
		return store.Session{}, err
	}

	// The session's own internal network, and the proxy's address on it. The
	// address is the guest's only way out, so it is both the provider base URL
	// and the HTTP proxy.
	session.Network = networkName(session.ID)
	proxyURL, err := s.sessionProxyURL(ctx, cfg, session.Network)
	if err != nil {
		_ = s.Store.RemoveProxyToken(session.ID)
		_ = os.RemoveAll(sessionDir)
		return store.Session{}, err
	}
	discard := func() {
		_ = s.Sandbox.Remove(ctx, containerName(session.ID))
		_ = s.Sandbox.RemoveNetwork(ctx, session.Network)
		_ = s.Store.RemoveProxyToken(session.ID)
		_ = os.RemoveAll(sessionDir)
		_ = os.RemoveAll(filepath.Join(s.Store.Paths().GuestConfigDir, session.ID))
	}

	if auth.Warning != "" && s.Logf != nil {
		s.Logf("session %s: %s", session.ID, auth.Warning)
	}
	session.ProxyAuth = auth.Mode
	session.Credential = auth.Source
	session.CredentialExpiresAt = auth.ExpiresAt

	if len(skillMounts) > 0 {
		session.SkillHashes = make(map[string]string, len(skillMounts))
		for _, m := range skillMounts {
			session.SkillHashes[m.Name] = m.Hash
		}
	}

	var guestConfig string
	var gitName, gitEmail string
	if shareConfig && session.Runtime == sandbox.RuntimeClaude {
		snap, err := s.snapshotSelectedClaudeConfig(session.ID, req.Skills == nil)
		if err != nil {
			discard()
			return store.Session{}, fmt.Errorf("copy claude configuration: %w", err)
		}
		guestConfig = snap.Dir
		if len(snap.Skipped) > 0 && s.Logf != nil {
			s.Logf("session %s: not copied into the guest: %s", session.ID, strings.Join(snap.Skipped, ", "))
		}
	}
	if shareConfig {
		gitName, gitEmail = s.gitIdentity()
	}

	if req.Constrained() {
		session.Policy = &store.SessionPolicy{Version: 1, AuthMode: auth.Mode, Clean: req.Clean, ShareConfig: shareConfig, Forwarding: "none"}
		if session.Credential == "" && auth.Mode == sandbox.AuthSubscription {
			session.Credential = "keychain:claude-subscription"
		}
		if shareConfig {
			session.Policy.IdentityHash = identityHash(gitName, gitEmail)
			session.Policy.GitName, session.Policy.GitEmail = gitName, gitEmail
			if guestConfig != "" {
				session.Policy.ConfigHash, err = strictTree(guestConfig, &treeBudget{bytes: guestConfigMaxTotal})
				if err != nil {
					discard()
					return store.Session{}, errors.New("cannot validate configuration snapshot")
				}
			}
		}
		skillMounts, err = s.snapshotSkills(session.ID, skillMounts)
		if err != nil {
			discard()
			return store.Session{}, err
		}
		for _, m := range skillMounts {
			session.SkillHashes[m.Name] = m.Hash
		}
	}

	createOpts := sandbox.CreateOptions{
		Direct:             session.Direct,
		Resume:             req.Resume,
		AgentVersion:       session.AgentVersion,
		ImageDigest:        session.ImageDigest,
		Image:              session.Image,
		ImageRecipe:        session.ImageRecipe,
		GuestArchitecture:  session.GuestArchitecture,
		Prompt:             req.Prompt,
		CPUs:               session.CPUs,
		MemoryGB:           session.MemoryGB,
		Name:               session.Name,
		ProxyToken:         proxyToken,
		ProxyEgress:        true,
		Network:            session.Network,
		SkipPermissions:    req.SkipPermissions,
		AuthMode:           auth.Mode,
		SubscriptionToken:  auth.Token,
		SkillMounts:        skillMounts,
		ClaudeTelemetryOff: cfg.ClaudeTelemetryOff,
		ClaudeConfigDir:    guestConfig,
		GitName:            gitName,
		GitEmail:           gitEmail,
	}
	if err := s.Sandbox.Create(ctx, containerName(session.ID), session.Runtime, session.Repos, sessionDir, proxyURL, createOpts); err != nil {
		discard()
		return store.Session{}, err
	}

	if err := s.Store.AddSession(session); err != nil {
		discard()
		return store.Session{}, err
	}

	return session, nil
}

// sessionProxyURL creates (or reuses) a session's network and returns the URL
// its guest reaches the proxy at: that network's gateway and the state
// directory's proxy port.
func (s *Service) sessionProxyURL(ctx context.Context, cfg store.Config, network string) (string, error) {
	gateway, err := s.Sandbox.CreateNetwork(ctx, network)
	if err != nil {
		return "", err
	}
	return "http://" + net.JoinHostPort(gateway, strconv.Itoa(cfg.ProxyPort)), nil
}

func (s *Service) Start(ctx context.Context, id string) error {
	unlock, err := s.strictMutationLock(id)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.ValidateLaunch(ctx, id); err != nil {
		return err
	}
	// A ready signal left by the last run would let the restarted guest start
	// its agent before the proxy listens again.
	_ = os.Remove(filepath.Join(s.Store.Paths().SessionsDir, id, sandbox.ProxyReadyFile))
	if err := s.Sandbox.Start(ctx, containerName(id)); err != nil {
		return err
	}
	return s.touch(id)
}

func (s *Service) Stop(ctx context.Context, id string) error {
	return s.Sandbox.Stop(ctx, containerName(id))
}

func (s *Service) Delete(ctx context.Context, id string) error {
	unlock, err := s.strictMutationLock(id)
	if err != nil {
		return err
	}
	defer unlock()
	row, err := s.Find(id)
	if err != nil {
		return err
	}
	if removeErr := s.Sandbox.Remove(ctx, containerName(id)); removeErr != nil && row.Policy != nil {
		return removeErr
	}

	removed, err := s.Store.RemoveSession(id)
	if err != nil {
		return err
	}

	// The network goes after the container, because the runtime will not
	// delete a network a container is attached to. A session from before
	// per-session networks has none of its own to delete.
	var networkErr error
	if removed.Network != "" {
		if err := s.Sandbox.RemoveNetwork(ctx, removed.Network); err != nil {
			networkErr = fmt.Errorf("session removed, but its network %s remains (delete it with `container network delete %s`): %w", removed.Network, removed.Network, err)
		}
	}

	// The token lives outside the session directory now, so removing that
	// directory no longer takes the credential with it.
	if err := s.Store.RemoveProxyToken(id); err != nil {
		return err
	}

	sessionDir := filepath.Join(s.Store.Paths().SessionsDir, id)
	if err := os.RemoveAll(sessionDir); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(s.Store.Paths().GuestConfigDir, id)); err != nil {
		return err
	}
	return networkErr
}

func (s *Service) AttachCmd(id string) (*exec.Cmd, error) {
	if err := s.ValidateLaunch(context.Background(), id); err != nil {
		return nil, err
	}
	return s.Sandbox.AttachCmd(containerName(id), s.attachOptions(id))
}

func (s *Service) DirectAttachCmd(ctx context.Context, id string) (*exec.Cmd, error) {
	if err := s.ValidateLaunch(ctx, id); err != nil {
		return nil, err
	}
	if !store.ValidSessionID(id) {
		return nil, fmt.Errorf("invalid session ID %q", id)
	}
	// Clear the previous run's marker before the VM starts. A fresh agent
	// should wait until this pane has checked that the proxy can be reached.
	ready := filepath.Join(s.Store.Paths().SessionsDir, id, sandbox.DirectProxyReadyFile)
	if err := os.Remove(ready); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("clear proxy readiness: %w", err)
	}
	if err := s.touch(id); err != nil {
		return nil, err
	}
	return s.Sandbox.AttachCmd(containerName(id), sandbox.AttachOptions{DirectContext: ctx})
}

// attachOptions describe how to rebuild a session whose tmux server has died.
//
// Best effort: a session record saint cannot read still attaches, it just comes
// back as a plain shell in the container's default directory rather than a
// running agent.
func (s *Service) attachOptions(id string) sandbox.AttachOptions {
	if s.Store == nil {
		return sandbox.AttachOptions{}
	}
	sessions, err := s.Store.LoadSessions()
	if err != nil {
		return sandbox.AttachOptions{}
	}
	for _, session := range sessions {
		if session.ID != id || len(session.Repos) == 0 {
			continue
		}
		workdir := session.Repos[0].Path
		opts := sandbox.AttachOptions{Workdir: workdir}
		if command, err := sandbox.AgentCommandVersion(session.Runtime, workdir, session.AgentVersion); err == nil {
			opts.Command = command
		}
		return opts
	}
	return sandbox.AttachOptions{}
}

func (s *Service) ContainerName(id string) string {
	return containerName(id)
}

func (s *Service) touch(id string) error {
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}
	err := s.Store.UpdateSession(id, func(session *store.Session) {
		session.LastRunAt = now
	})
	if errors.Is(err, store.ErrSessionNotFound) {
		return fmt.Errorf("session %q not found", id)
	}
	return err
}

func containerName(id string) string {
	return "saint-" + id
}

// networkName is a session's own network. It shares the container's name,
// which keeps the pair recognisable in `container network ls`; networks and
// containers are separate namespaces in the runtime.
func networkName(id string) string {
	return "saint-" + id
}

func newSessionID() (string, error) {
	var raw [5]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])), nil
}
