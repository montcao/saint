package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// EgressPolicy is a creation-time policy snapshot. Normalize before storing it;
// never reuse caller-owned slices. Explicit policies replace installation rules.
type EgressPolicy struct {
	Provider string   `json:"provider,omitempty"`
	Version  int      `json:"version"`
	Allow    []string `json:"allow"`
	Deny     []string `json:"deny"`
	Unknown  string   `json:"unknown"`
	Identity string   `json:"identity"`
}

// Snapshot validates and clones a policy, deriving its canonical SHA-256 identity.
// A nil policy preserves legacy installation policy behavior.
func (p *EgressPolicy) Snapshot() (*EgressPolicy, error) {
	if p == nil {
		return nil, nil
	}
	if p.Version != 1 {
		return nil, fmt.Errorf("unsupported egress policy version")
	}
	if p.Unknown != "deny" && p.Unknown != "ask" {
		return nil, fmt.Errorf("egress unknown must be deny or ask")
	}
	if (p.Unknown == "deny" && p.Provider != "" && p.Provider != "none") || (p.Unknown == "ask" && p.Provider != "herdr" && p.Provider != "external") {
		return nil, fmt.Errorf("approval provider is inconsistent with policy mode")
	}
	if len(p.Allow)+len(p.Deny) > 128 {
		return nil, fmt.Errorf("too many session host rules")
	}
	normalize := func(rules []string) ([]string, error) {
		out := make([]string, 0, len(rules))
		for _, raw := range rules {
			rule := strings.ToLower(strings.TrimSpace(raw))
			host := strings.TrimPrefix(strings.TrimPrefix(rule, "*"), ".")
			if host == "" || len(host) > 253 {
				return nil, fmt.Errorf("invalid egress host rule")
			}
			for _, label := range strings.Split(host, ".") {
				if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
					return nil, fmt.Errorf("invalid egress host rule")
				}
				for _, c := range label {
					if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
						return nil, fmt.Errorf("invalid egress host rule")
					}
				}
			}
			if strings.HasPrefix(rule, "*") && !strings.HasPrefix(rule, "*.") {
				return nil, fmt.Errorf("invalid egress wildcard")
			}
			if strings.HasPrefix(rule, ".") {
				rule = "*" + rule
			}
			out = append(out, rule)
		}
		slices.Sort(out)
		return slices.Compact(out), nil
	}
	allow, err := normalize(p.Allow)
	if err != nil {
		return nil, err
	}
	deny, err := normalize(p.Deny)
	if err != nil {
		return nil, err
	}
	out := &EgressPolicy{Version: 1, Allow: allow, Deny: deny, Unknown: p.Unknown, Provider: p.Provider}
	canonical, _ := json.Marshal(struct {
		Version  int      `json:"version"`
		Allow    []string `json:"allow"`
		Deny     []string `json:"deny"`
		Unknown  string   `json:"unknown"`
		Provider string   `json:"provider,omitempty"`
	}{out.Version, out.Allow, out.Deny, out.Unknown, out.Provider})
	digest := sha256.Sum256(canonical)
	out.Identity = "sha256:" + hex.EncodeToString(digest[:])
	if p.Identity != "" && p.Identity != out.Identity {
		return nil, fmt.Errorf("egress policy identity mismatch")
	}
	return out, nil
}

// Validate requires a retained canonical identity, unlike creation input.
func (p *EgressPolicy) Validate() error {
	if p == nil || p.Identity == "" {
		return fmt.Errorf("missing retained policy identity")
	}
	snapshot, err := p.Snapshot()
	if err != nil {
		return err
	}
	if !slices.Equal(p.Allow, snapshot.Allow) || !slices.Equal(p.Deny, snapshot.Deny) {
		return fmt.Errorf("noncanonical retained policy")
	}
	return nil
}

func NewEgressPolicy(mode, provider string, hosts []string) (*EgressPolicy, error) {
	return (&EgressPolicy{Version: 1, Unknown: mode, Provider: provider, Allow: hosts}).Snapshot()
}

func policyRuleMatches(rule, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if strings.HasPrefix(rule, "*.") {
		domain := strings.TrimPrefix(rule, "*.")
		return host == domain || strings.HasSuffix(host, "."+domain)
	}
	return host == rule
}
func (p *EgressPolicy) Denies(host string) bool {
	for _, rule := range p.Deny {
		if policyRuleMatches(rule, host) {
			return true
		}
	}
	return false
}
func (p *EgressPolicy) Allows(host string) bool {
	if p.Denies(host) {
		return false
	}
	for _, rule := range p.Allow {
		if policyRuleMatches(rule, host) {
			return true
		}
	}
	return false
}
