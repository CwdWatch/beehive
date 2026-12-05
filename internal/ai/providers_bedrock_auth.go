package ai

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// AwsCredentials are static AWS credentials from the standard environment or shared file.
type AwsCredentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    *string
}

func profileSectionMatches(name, profile string) bool {
	if name == profile || name == "profile "+profile {
		return true
	}
	fields := strings.Fields(name)
	return len(fields) > 0 && fields[len(fields)-1] == profile
}
func parseINICredentials(text, section string) *AwsCredentials {
	in := false
	var access, secret, token *string
	for _, line := range strings.Split(text, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			in = profileSectionMatches(strings.TrimSpace(s[1:len(s)-1]), section)
			continue
		}
		if !in {
			continue
		}
		key, value, ok := strings.Cut(s, "=")
		if !ok {
			continue
		}
		v := strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "aws_access_key_id":
			access = &v
		case "aws_secret_access_key":
			secret = &v
		case "aws_session_token":
			token = &v
		}
	}
	if access == nil || secret == nil {
		return nil
	}
	return &AwsCredentials{*access, *secret, token}
}

// AwsFilePaths identifies the two standard AWS profile files.
type AwsFilePaths struct {
	Credentials string
	Config      string
}

func awsFilePaths(lookup func(string) (string, bool), home string) AwsFilePaths {
	path := func(variable, defaultRel string) string {
		if value, ok := lookup(variable); ok {
			return value
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, defaultRel)
	}
	return AwsFilePaths{Credentials: path("AWS_SHARED_CREDENTIALS_FILE", ".aws/credentials"), Config: path("AWS_CONFIG_FILE", ".aws/config")}
}

func ResolveBedrockCredentials(profile string, lookup func(string) (string, bool), home string) (*AwsCredentials, error) {
	return ResolveBedrockCredentialsContext(context.Background(), profile, lookup, home)
}

func ResolveBedrockCredentialsContext(ctx context.Context, profile string, lookup func(string) (string, bool), home string) (*AwsCredentials, error) {
	if skip, _ := lookup("AWS_BEDROCK_SKIP_AUTH"); skip == "1" {
		return &AwsCredentials{AccessKeyID: "dummy-access-key", SecretAccessKey: "dummy-secret-key"}, nil
	}
	access, aok := lookup("AWS_ACCESS_KEY_ID")
	secret, sok := lookup("AWS_SECRET_ACCESS_KEY")
	if aok && access != "" && sok && secret != "" {
		var token *string
		if v, ok := lookup("AWS_SESSION_TOKEN"); ok && v != "" {
			token = &v
		}
		return &AwsCredentials{access, secret, token}, nil
	}
	if profile == "" {
		if v, ok := lookup("AWS_PROFILE"); ok && v != "" {
			profile = v
		} else {
			profile = "default"
		}
	}
	paths := awsFilePaths(lookup, home)
	if paths.Credentials != "" {
		if data, err := os.ReadFile(paths.Credentials); err == nil {
			if creds := parseINICredentials(string(data), profile); creds != nil {
				return creds, nil
			}
		}
	}
	if paths.Config != "" {
		if data, err := os.ReadFile(paths.Config); err == nil {
			credentials, processErr := CredentialsFromProcess(ctx, profile, string(data))
			if credentials != nil || processErr != nil {
				return credentials, processErr
			}
		}
	}
	return nil, fmt.Errorf("AWS credentials for profile %q not found", profile)
}

type SigV4Params struct {
	Method, Path, Host, Region, Service string
	Body                                []byte
	ExtraSignedHeaders                  [][2]string
}

func sha256Hex(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(data)
	return m.Sum(nil)
}
func uriEncodeSigV4Path(path string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for _, v := range []byte(path) {
		if v >= 'a' && v <= 'z' || v >= 'A' && v <= 'Z' || v >= '0' && v <= '9' || strings.ContainsRune("-_.~/", rune(v)) {
			b.WriteByte(v)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[v>>4])
			b.WriteByte(hexDigits[v&15])
		}
	}
	return b.String()
}
func SigV4HeadersAt(p SigV4Params, c AwsCredentials, unixSeconds int64) (string, string, *string) {
	now := time.Unix(unixSeconds, 0).UTC()
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	headers := [][2]string{{"content-type", "application/json"}, {"host", p.Host}, {"x-amz-date", amzDate}}
	for _, h := range p.ExtraSignedHeaders {
		headers = append(headers, [2]string{strings.ToLower(h[0]), strings.Join(strings.Fields(h[1]), " ")})
	}
	if c.SessionToken != nil {
		headers = append(headers, [2]string{"x-amz-security-token", *c.SessionToken})
	}
	sort.Slice(headers, func(i, j int) bool { return headers[i][0] < headers[j][0] })
	names := make([]string, len(headers))
	var canonical strings.Builder
	for i, h := range headers {
		names[i] = h[0]
		canonical.WriteString(h[0])
		canonical.WriteByte(':')
		canonical.WriteString(h[1])
		canonical.WriteByte('\n')
	}
	signed := strings.Join(names, ";")
	canonicalRequest := p.Method + "\n" + uriEncodeSigV4Path(p.Path) + "\n\n" + canonical.String() + "\n" + signed + "\n" + sha256Hex(p.Body)
	scope := date + "/" + p.Region + "/" + p.Service + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	dateKey := hmacSHA256([]byte("AWS4"+c.SecretAccessKey), []byte(date))
	regionKey := hmacSHA256(dateKey, []byte(p.Region))
	serviceKey := hmacSHA256(regionKey, []byte(p.Service))
	signingKey := hmacSHA256(serviceKey, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(signingKey, []byte(toSign)))
	authorization := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", c.AccessKeyID, scope, signed, signature)
	return amzDate, authorization, c.SessionToken
}

func SigV4Headers(p SigV4Params, c AwsCredentials) (string, string, *string) {
	return SigV4HeadersAt(p, c, time.Now().Unix())
}

func GetConfiguredBedrockRegion(region *string) *string {
	if region != nil {
		return region
	}
	for _, name := range []string{"AWS_REGION", "AWS_DEFAULT_REGION"} {
		if v := os.Getenv(name); v != "" {
			return &v
		}
	}
	return nil
}
func HasConfiguredBedrockProfile() bool { return os.Getenv("AWS_PROFILE") != "" }
func GetStandardBedrockEndpointRegion(baseURL string) *string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	rest := strings.TrimPrefix(host, "bedrock-runtime-fips")
	if rest == host {
		rest = strings.TrimPrefix(host, "bedrock-runtime")
	}
	if rest == host || !strings.HasPrefix(rest, ".") {
		return nil
	}
	rest = strings.TrimPrefix(rest, ".")
	for _, suffix := range []string{".amazonaws.com", ".amazonaws.com.cn"} {
		if strings.HasSuffix(rest, suffix) {
			rest = strings.TrimSuffix(rest, suffix)
			break
		}
	}
	if rest == "" || strings.Contains(rest, ".") {
		return nil
	}
	for _, r := range rest {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return nil
		}
	}
	return &rest
}
func ShouldUseExplicitBedrockEndpoint(baseURL string, configuredRegion *string, hasProfile bool) bool {
	r := GetStandardBedrockEndpointRegion(baseURL)
	return r == nil || configuredRegion == nil && !hasProfile
}

func envRegionOrProfile(lookup func(string) (string, bool), home string) *string {
	for _, key := range []string{"AWS_REGION", "AWS_DEFAULT_REGION"} {
		if v, ok := lookup(key); ok && v != "" {
			return &v
		}
	}
	profile, ok := lookup("AWS_PROFILE")
	if !ok || profile == "" {
		return nil
	}
	paths := awsFilePaths(lookup, home)
	if paths.Config == "" {
		return nil
	}
	data, err := os.ReadFile(paths.Config)
	if err != nil {
		return nil
	}
	in := false
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			name := strings.TrimSpace(s[1 : len(s)-1])
			in = name == "profile "+profile || name == profile
			continue
		}
		if !in {
			continue
		}
		k, v, ok := strings.Cut(s, "=")
		if ok && strings.TrimSpace(k) == "region" {
			r := strings.TrimSpace(v)
			return &r
		}
	}
	return nil
}
func ResolveBedrockEndpoint(baseURL string, region *string, lookup func(string) (string, bool), home string) (string, string) {
	configured := region
	if configured == nil {
		for _, key := range []string{"AWS_REGION", "AWS_DEFAULT_REGION"} {
			if v, ok := lookup(key); ok && v != "" {
				configured = &v
				break
			}
		}
	}
	profile, _ := lookup("AWS_PROFILE")
	explicit := ShouldUseExplicitBedrockEndpoint(baseURL, configured, profile != "")
	if explicit && baseURL != "" {
		resolved := configured
		if resolved == nil {
			resolved = GetStandardBedrockEndpointRegion(baseURL)
		}
		if resolved == nil {
			resolved = envRegionOrProfile(lookup, home)
		}
		if resolved == nil {
			v := "us-east-1"
			resolved = &v
		}
		return strings.TrimRight(baseURL, "/"), *resolved
	}
	resolved := configured
	if resolved == nil {
		resolved = envRegionOrProfile(lookup, home)
	}
	if resolved == nil {
		v := "us-east-1"
		resolved = &v
	}
	return "https://bedrock-runtime." + *resolved + ".amazonaws.com", *resolved
}
