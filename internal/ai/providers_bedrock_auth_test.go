package ai

import "testing"

func TestParseINICredentials(t *testing.T) {
	got := parseINICredentials("[other]\naws_access_key_id=no\n[profile prod]\naws_access_key_id = AKIA\naws_secret_access_key=secret\naws_session_token=token", "prod")
	if got == nil || got.AccessKeyID != "AKIA" || got.SecretAccessKey != "secret" || got.SessionToken == nil || *got.SessionToken != "token" {
		t.Fatalf("%+v", got)
	}
}

func TestAwsFilePathsOverridesNeedNoHome(t *testing.T) {
	p := awsFilePaths(func(k string) (string, bool) {
		if k == "AWS_CONFIG_FILE" {
			return "/config", true
		}
		return "", false
	}, "")
	if p.Config != "/config" || p.Credentials != "" {
		t.Fatalf("%+v", p)
	}
}

func TestBedrockCredentialResolutionPrefersEnv(t *testing.T) {
	values := map[string]string{"AWS_ACCESS_KEY_ID": "key", "AWS_SECRET_ACCESS_KEY": "secret", "AWS_SESSION_TOKEN": "session"}
	got, err := ResolveBedrockCredentials("", func(k string) (string, bool) { v, ok := values[k]; return v, ok }, "")
	if err != nil || got == nil || got.AccessKeyID != "key" || got.SessionToken == nil || *got.SessionToken != "session" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestBedrockSigV4MatchesReference(t *testing.T) {
	p := SigV4Params{Method: "POST", Path: "/model/anthropic.claude-3-5-haiku-20241022-v1%3A0/converse-stream", Host: "bedrock-runtime.us-east-1.amazonaws.com", Region: "us-east-1", Service: "bedrock", Body: []byte(`{"messages":[]}`)}
	c := AwsCredentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}
	date, auth, _ := SigV4HeadersAt(p, c, 1440938160)
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/bedrock/aws4_request, SignedHeaders=content-type;host;x-amz-date, Signature=2b962e4a0a2957cde2764ba8f78dae35436939649a081a25a45c3bd64dfe16d2"
	if date != "20150830T123600Z" || auth != want {
		t.Fatalf("%s %s", date, auth)
	}
}

func TestStandardBedrockEndpointRegionAndSelection(t *testing.T) {
	if got := GetStandardBedrockEndpointRegion("https://bedrock-runtime-fips.us-gov-west-1.amazonaws.com"); got == nil || *got != "us-gov-west-1" {
		t.Fatalf("%v", got)
	}
	if ShouldUseExplicitBedrockEndpoint("https://bedrock-runtime.us-west-2.amazonaws.com", nil, false) != true {
		t.Fatal("endpoint region should supply missing region")
	}
	r := "us-east-1"
	if ShouldUseExplicitBedrockEndpoint("https://bedrock-runtime.us-west-2.amazonaws.com", &r, false) {
		t.Fatal("configured region selects standard endpoint")
	}
}

func TestResolveBedrockEndpointUsesExplicitRegion(t *testing.T) {
	endpoint, region := ResolveBedrockEndpoint("", nil, func(k string) (string, bool) {
		if k == "AWS_REGION" {
			return "eu-central-1", true
		}
		return "", false
	}, "")
	if region != "eu-central-1" || endpoint != "https://bedrock-runtime.eu-central-1.amazonaws.com" {
		t.Fatalf("%s %s", endpoint, region)
	}
}
