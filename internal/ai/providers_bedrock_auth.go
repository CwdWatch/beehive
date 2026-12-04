package ai

import "strings"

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
