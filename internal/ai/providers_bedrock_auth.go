package ai

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	return nil, fmt.Errorf("AWS credentials for profile %q not found", profile)
}
