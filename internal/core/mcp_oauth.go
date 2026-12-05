package core

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// McpOAuthConfig is the OAuth setup shared by catalog and user MCP servers.
type McpOAuthConfig struct {
	Server       string
	Label        string
	URL          string
	ClientID     *string
	CallbackPort *uint16
	ClientSecret *string
	Scopes       *string
}

// McpLoginUi is the interactive surface used by MCP OAuth login.
type McpLoginUi interface {
	OnProgress(message string)
	OnAuth(url, instructions string)
	OnPrompt(message, placeholder string) (string, error)
	OnManualCodeInput() <-chan *string
}

type oauthResourceBinding struct {
	resource     *string
	issuer       *string
	audienceMode *string
}

func oauthCredential(token OAuthTokenResponse, tokenEndpoint, clientID string, endpoint *string, binding oauthResourceBinding, previousRefresh *string) AuthCredential {
	refresh := token.RefreshToken
	if refresh == nil {
		refresh = previousRefresh
	}
	expiresIn := int64(3600)
	if token.ExpiresIn != nil {
		expiresIn = *token.ExpiresIn
	}
	return AuthCredential{
		Type: "oauth", Access: token.AccessToken, Refresh: refresh,
		Expires:  time.Now().UnixMilli() + expiresIn*1000 - tokenExpiryBufferMS,
		Endpoint: endpoint, TokenEndpoint: stringPointer(tokenEndpoint),
		ClientID: nonEmptyPointer(clientID), Resource: binding.resource,
		Issuer: binding.issuer, AudienceMode: binding.audienceMode,
	}
}

func nonEmptyPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func stringPointer(value string) *string { return &value }

func oauthAuthorizationURL(endpoint string, params [][2]string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || !u.IsAbs() {
		return "", errors.New("Authorization endpoint is invalid")
	}
	query := u.Query()
	for _, pair := range params {
		query.Add(pair[0], pair[1])
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func mcpLogin(ctx context.Context, http OAuthHttp, config McpOAuthConfig, ui McpLoginUi) (AuthCredential, error) {
	if err := validateOAuthCallbackPort(config.CallbackPort); err != nil {
		return AuthCredential{}, err
	}
	discovery, err := discover(ctx, http, config.URL)
	if err != nil {
		return AuthCredential{}, err
	}
	issuer := discovery.Metadata.Issuer
	if discovery.Issuer != nil {
		issuer = *discovery.Issuer
	}
	ui.OnProgress("Discovered " + issuer)
	scope := ""
	if config.Scopes != nil {
		scope = *config.Scopes
	} else if discovery.ProtectedResource != nil && len(discovery.ProtectedResource.ScopesSupported) > 0 {
		scope = strings.Join(discovery.ProtectedResource.ScopesSupported, " ")
	}
	clientID := ""
	if config.ClientID != nil {
		clientID = *config.ClientID
	} else {
		if discovery.Metadata.RegistrationEndpoint == nil {
			return AuthCredential{}, fmt.Errorf("%s does not support dynamic client registration and no clientId was configured. Set a pre-registered client id for this server.", config.Label)
		}
		ui.OnProgress("Registering OAuth client…")
		var requestedScope *string
		if scope != "" {
			requestedScope = &scope
		}
		clientID, err = registerOAuthClient(ctx, http, *discovery.Metadata.RegistrationEndpoint, config.Label, requestedScope, config.CallbackPort)
		if err != nil {
			return AuthCredential{}, err
		}
	}
	verifier, challenge := generatePKCE()
	state := randomOAuthState()
	callback, err := startOAuthCallbackServer(config.Label, config.CallbackPort)
	if err != nil {
		return AuthCredential{}, err
	}
	defer callback.cancel()
	redirectURI := callback.redirectURI()
	authParams := [][2]string{
		{"client_id", clientID}, {"response_type", "code"}, {"redirect_uri", redirectURI},
		{"code_challenge", challenge}, {"code_challenge_method", "S256"}, {"state", state},
	}
	if scope != "" {
		authParams = append(authParams, [2]string{"scope", scope})
	}
	if discovery.Resource != nil {
		authParams = append(authParams, [2]string{"resource", *discovery.Resource})
	}
	if discovery.Metadata.Issuer == "https://accounts.google.com" {
		authParams = append(authParams, [2]string{"access_type", "offline"}, [2]string{"prompt", "consent"})
	}
	authURL, err := oauthAuthorizationURL(discovery.Metadata.AuthorizationEndpoint, authParams)
	if err != nil {
		return AuthCredential{}, err
	}
	ui.OnAuth(authURL, "Complete login in your browser. If the browser is on another machine, paste the final redirect URL here.")

	code, manualErr, err := awaitOAuthCode(ctx, callback, ui, state, redirectURI)
	if err != nil {
		return AuthCredential{}, err
	}
	if code == nil {
		if manualErr != nil {
			return AuthCredential{}, manualErr
		}
		return AuthCredential{}, errors.New("Missing authorization code")
	}
	if code.State != state {
		return AuthCredential{}, errors.New("OAuth state mismatch")
	}
	ui.OnProgress("Exchanging authorization code for tokens…")
	tokenParams := [][2]string{
		{"grant_type", "authorization_code"}, {"code", code.Code},
		{"redirect_uri", redirectURI}, {"client_id", clientID}, {"code_verifier", verifier},
	}
	if config.ClientSecret != nil {
		tokenParams = append(tokenParams, [2]string{"client_secret", *config.ClientSecret})
	}
	if discovery.Resource != nil {
		tokenParams = append(tokenParams, [2]string{"resource", *discovery.Resource})
	}
	token, err := exchangeOAuthToken(ctx, http, discovery.Metadata.TokenEndpoint, tokenParams)
	if err != nil {
		return AuthCredential{}, err
	}
	var audience *string
	if discovery.AudienceMode != nil {
		value := string(*discovery.AudienceMode)
		audience = &value
	}
	return oauthCredential(token, discovery.Metadata.TokenEndpoint, clientID, &config.URL,
		oauthResourceBinding{resource: discovery.Resource, issuer: discovery.Issuer, audienceMode: audience}, nil), nil
}

func awaitOAuthCode(ctx context.Context, callback *oauthCallbackServer, ui McpLoginUi, state, redirectURI string) (*oauthCallbackCode, error, error) {
	manual := ui.OnManualCodeInput()
	if manual == nil {
		code, err := callback.wait(ctx)
		if err != nil || code != nil {
			return code, nil, err
		}
		input, err := ui.OnPrompt("Paste the authorization code or full redirect URL:", redirectURI)
		if err != nil {
			return nil, nil, err
		}
		codeText, echoedState, err := parseRedirectInput(input, state)
		if err != nil {
			return nil, err, nil
		}
		return &oauthCallbackCode{Code: codeText, State: echoedState}, nil, nil
	}
	for {
		select {
		case result := <-callback.result:
			if result.code != nil {
				return result.code, nil, nil
			}
			input, err := ui.OnPrompt("Paste the authorization code or full redirect URL:", redirectURI)
			if err != nil {
				return nil, nil, err
			}
			codeText, echoedState, err := parseRedirectInput(input, state)
			if err != nil {
				return nil, err, nil
			}
			return &oauthCallbackCode{Code: codeText, State: echoedState}, nil, nil
		case input, ok := <-manual:
			if !ok || input == nil {
				if result, settled := oauthCallbackAfterGrace(ctx, callback); settled {
					if result != nil {
						return result, nil, nil
					}
					return nil, nil, nil
				}
				return nil, nil, nil
			}
			codeText, echoedState, parseErr := parseRedirectInput(*input, state)
			if parseErr == nil {
				callback.cancel()
				select {
				case result := <-callback.result:
					if result.code != nil {
						return result.code, nil, nil
					}
				default:
				}
				return &oauthCallbackCode{Code: codeText, State: echoedState}, nil, nil
			}
			if result, settled := oauthCallbackAfterGrace(ctx, callback); settled && result != nil {
				return result, nil, nil
			}
			return nil, parseErr, nil
		case <-ctx.Done():
			callback.cancel()
			return nil, nil, ctx.Err()
		}
	}
}

func oauthCallbackAfterGrace(ctx context.Context, callback *oauthCallbackServer) (*oauthCallbackCode, bool) {
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case result := <-callback.result:
		return result.code, true
	case <-timer.C:
		callback.cancel()
		select {
		case result := <-callback.result:
			return result.code, true
		default:
			return nil, true
		}
	case <-ctx.Done():
		callback.cancel()
		return nil, false
	}
}

func mcpRefreshToken(ctx context.Context, http OAuthHttp, config McpOAuthConfig, credential AuthCredential) (AuthCredential, error) {
	if credential.Type != "oauth" {
		return AuthCredential{}, fmt.Errorf("Stored credentials for %s are not OAuth; re-run /mcp login %s", config.Label, config.Server)
	}
	if credential.Endpoint == nil || *credential.Endpoint != config.URL {
		return AuthCredential{}, fmt.Errorf("Stored OAuth credentials are not bound to %s; re-run /mcp login %s", config.URL, config.Server)
	}
	endpointURL, err := validatedHTTPSURL(config.URL, "MCP endpoint")
	if err != nil {
		return AuthCredential{}, err
	}
	configuredResource := canonicalResource(endpointURL)
	if credential.Resource != nil {
		storedURL, err := validatedHTTPSURL(*credential.Resource, "Stored resource audience")
		if err != nil {
			return AuthCredential{}, err
		}
		allowedAudience := configuredResource
		if credential.AudienceMode != nil && *credential.AudienceMode == "origin" {
			allowedAudience = origin(endpointURL)
		}
		if canonicalResource(storedURL) != allowedAudience {
			return AuthCredential{}, fmt.Errorf("Stored OAuth credentials are not bound to %s; re-run /mcp login %s", allowedAudience, config.Server)
		}
	}
	if (credential.Resource == nil) != (credential.Issuer == nil) {
		return AuthCredential{}, fmt.Errorf("Stored OAuth credentials for %s have incomplete resource binding; re-run /mcp login %s", config.Label, config.Server)
	}
	if credential.Resource != nil && credential.AudienceMode != nil && *credential.AudienceMode != "exact" && *credential.AudienceMode != "origin" {
		return AuthCredential{}, fmt.Errorf("Stored OAuth credentials for %s have an unknown audience mode; re-run /mcp login %s", config.Label, config.Server)
	}
	legacyAudience := credential.Resource != nil && credential.AudienceMode == nil
	if credential.Issuer != nil {
		if _, err := validatedHTTPSURL(*credential.Issuer, "Stored authorization server issuer"); err != nil {
			return AuthCredential{}, err
		}
	}
	if credential.Refresh == nil || *credential.Refresh == "" {
		return AuthCredential{}, fmt.Errorf("No refresh token stored for %s; re-run /mcp login %s", config.Label, config.Server)
	}
	discovery, err := discover(ctx, http, config.URL)
	if err != nil {
		return AuthCredential{}, err
	}
	if (credential.Resource != nil) != (discovery.Resource != nil) {
		return AuthCredential{}, fmt.Errorf("OAuth discovery mode changed for %s; re-run /mcp login %s", config.URL, config.Server)
	}
	if credential.Resource != nil {
		if *credential.Resource != *discovery.Resource || credential.Issuer == nil || *credential.Issuer != *discovery.Issuer {
			return AuthCredential{}, fmt.Errorf("Stored OAuth credentials do not match current protected-resource metadata for %s", config.URL)
		}
		if legacyAudience && (discovery.AudienceMode == nil || *discovery.AudienceMode != AudienceExact) {
			return AuthCredential{}, fmt.Errorf("Stored OAuth credentials for %s predate origin-level resource audiences and may not be refreshed against them; re-run /mcp login %s", config.Label, config.Server)
		}
		if !legacyAudience && (discovery.AudienceMode == nil || string(*discovery.AudienceMode) != *credential.AudienceMode) {
			return AuthCredential{}, fmt.Errorf("Stored OAuth credentials do not match current resource audience for %s; re-run /mcp login %s", config.URL, config.Server)
		}
	}
	tokenEndpoint := discovery.Metadata.TokenEndpoint
	if credential.TokenEndpoint != nil {
		if *credential.TokenEndpoint != discovery.Metadata.TokenEndpoint {
			return AuthCredential{}, fmt.Errorf("Stored OAuth token endpoint does not match current authorization-server metadata for %s", config.URL)
		}
		tokenEndpoint = *credential.TokenEndpoint
	}
	clientID := ""
	if credential.ClientID != nil {
		clientID = *credential.ClientID
	} else if config.ClientID != nil {
		clientID = *config.ClientID
	}
	if tokenEndpoint == "" {
		return AuthCredential{}, fmt.Errorf("No token endpoint stored for %s; re-run /mcp login %s", config.Label, config.Server)
	}
	params := [][2]string{{"grant_type", "refresh_token"}, {"refresh_token", *credential.Refresh}}
	if clientID != "" {
		params = append(params, [2]string{"client_id", clientID})
	}
	if config.ClientSecret != nil {
		params = append(params, [2]string{"client_secret", *config.ClientSecret})
	}
	if credential.Resource != nil {
		params = append(params, [2]string{"resource", *credential.Resource})
	}
	token, err := exchangeOAuthToken(ctx, http, tokenEndpoint, params)
	if err != nil {
		return AuthCredential{}, err
	}
	return oauthCredential(token, tokenEndpoint, clientID, credential.Endpoint, oauthResourceBinding{
		resource: credential.Resource, issuer: credential.Issuer, audienceMode: credential.AudienceMode,
	}, credential.Refresh), nil
}
