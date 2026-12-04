package ai

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const credentialRefreshMarginSeconds int64 = 300

type credentialExpiry struct {
	never bool
	at    int64
	cache bool
}
type cachedCredential struct {
	value     AwsCredentials
	expiresAt *int64
}

var credentialProcessCache = struct {
	sync.Mutex
	entries map[string]cachedCredential
}{entries: map[string]cachedCredential{}}

func findCredentialProcess(config, profile string) string {
	in := false
	for _, line := range strings.Split(config, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			in = profileSectionMatches(strings.TrimSpace(s[1:len(s)-1]), profile)
			continue
		}
		if !in {
			continue
		}
		k, v, ok := strings.Cut(s, "=")
		if ok && strings.TrimSpace(k) == "credential_process" && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
func parseCredentialExpiry(value string) *int64 {
	s := strings.TrimSpace(value)
	if len(s) < 20 {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	v := t.Unix()
	return &v
}
func parseCredentialProcessOutput(data []byte) (AwsCredentials, credentialExpiry, bool) {
	var v struct {
		Access     string  `json:"AccessKeyId"`
		Secret     string  `json:"SecretAccessKey"`
		Token      string  `json:"SessionToken"`
		Expiration *string `json:"Expiration"`
	}
	if json.Unmarshal(data, &v) != nil || v.Access == "" || v.Secret == "" {
		return AwsCredentials{}, credentialExpiry{}, false
	}
	out := AwsCredentials{AccessKeyID: v.Access, SecretAccessKey: v.Secret}
	if v.Token != "" {
		out.SessionToken = &v.Token
	}
	exp := credentialExpiry{never: v.Expiration == nil, cache: v.Expiration == nil}
	if v.Expiration != nil {
		if at := parseCredentialExpiry(*v.Expiration); at != nil {
			exp.at = *at
			exp.cache = true
		}
	}
	return out, exp, true
}
func runCredentialProcess(ctx context.Context, command string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	return cmd.Output()
}
func CredentialsFromProcess(ctx context.Context, profile, config string) (*AwsCredentials, error) {
	command := findCredentialProcess(config, profile)
	if command == "" {
		return nil, nil
	}
	now := time.Now().Unix()
	key := profile + "\x00" + command
	credentialProcessCache.Lock()
	entry, ok := credentialProcessCache.entries[key]
	valid := ok && (entry.expiresAt == nil || *entry.expiresAt > now+credentialRefreshMarginSeconds)
	credentialProcessCache.Unlock()
	if valid {
		return &entry.value, nil
	}
	raw, err := runCredentialProcess(ctx, command)
	if err != nil {
		return nil, err
	}
	creds, expiry, ok := parseCredentialProcessOutput(raw)
	if !ok {
		return nil, nil
	}
	var expires *int64
	if expiry.cache && !expiry.never {
		v := expiry.at
		expires = &v
	}
	if expiry.cache {
		credentialProcessCache.Lock()
		credentialProcessCache.entries[key] = cachedCredential{creds, expires}
		credentialProcessCache.Unlock()
	}
	return &creds, nil
}
