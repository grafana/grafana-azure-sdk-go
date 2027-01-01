//go:build azureintegration

package aztokenprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/grafana/grafana-azure-sdk-go/v2/azcredentials"
	"github.com/grafana/grafana-azure-sdk-go/v2/azsettings"
	"github.com/grafana/grafana-azure-sdk-go/v2/azusercontext"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/backend/log"
	"github.com/grafana/grafana-plugin-sdk-go/config"
)

const (
	azureIntegrationConfigEnv = "AZURE_INTEGRATION_CONFIG_FILE"
	armHost                   = "management.azure.com"
	armScope                  = "https://" + armHost + "/.default"
	idTokenRejected           = "AADSTS240002"
)

type currentUserIntegrationApp struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

type currentUserIntegrationConfig struct {
	TenantID                 string                    `json:"tenantId"`
	ExpectedSubscriptionID   string                    `json:"expectedSubscriptionId"`
	ImplicitOff              currentUserIntegrationApp `json:"implicitOff"`
	ImplicitOn               currentUserIntegrationApp `json:"implicitOn"`
	ImplicitOffAccessToken   string                    `json:"implicitOffAccessToken"`
	ImplicitOffPairedIDToken string                    `json:"implicitOffPairedIdToken"`
	ImplicitOnFallbackID     string                    `json:"implicitOnFallbackIdToken"`
	ImplicitOffFallbackID    string                    `json:"implicitOffFallbackIdToken"`
}

func TestAzureIntegrationCurrentUserOBO(t *testing.T) {
	path, configured := os.LookupEnv(azureIntegrationConfigEnv)
	if !configured {
		t.Skip("live Azure integration is not opted in; set " + azureIntegrationConfigEnv)
	}
	fixture, err := loadCurrentUserIntegrationConfig(path)
	if err != nil {
		t.Fatal(err) // The loader returns only fixed, sanitized configuration errors.
	}

	for _, tc := range []struct {
		name, accessToken, idToken string
		app                        currentUserIntegrationApp
		wantRejection              bool
	}{
		{name: "app_access_token_implicit_off", app: fixture.ImplicitOff, accessToken: fixture.ImplicitOffAccessToken, idToken: fixture.ImplicitOffPairedIDToken},
		{name: "id_token_fallback_implicit_on", app: fixture.ImplicitOn, idToken: fixture.ImplicitOnFallbackID},
		{name: "id_token_fallback_implicit_off", app: fixture.ImplicitOff, idToken: fixture.ImplicitOffFallbackID, wantRejection: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := isolatedCurrentUserIntegrationClient(t)
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			ctx = config.WithGrafanaConfig(ctx, config.NewGrafanaCfg(map[string]string{
				azsettings.UserIdentityEnabled:                    "true",
				azsettings.UserIdentityFallbackCredentialsEnabled: "false",
				azsettings.UserIdentityClientAuthentication:       ClientSecret,
				azsettings.UserIdentityClientID:                   tc.app.ClientID,
				azsettings.UserIdentityClientSecret:               tc.app.ClientSecret,
				azsettings.UserIdentityTokenURL:                   "https://login.microsoftonline.com/" + fixture.TenantID + "/oauth2/v2.0/token",
			}))
			ctx = azusercontext.WithCurrentUser(ctx, azusercontext.CurrentUserContext{
				User:        &backend.User{Login: "azure-integration-user"},
				AccessToken: tc.accessToken,
				IdToken:     tc.idToken,
			})
			settings, err := azsettings.ReadSettings(ctx)
			if err != nil {
				t.Fatal("could not read SDK current-user settings")
			}
			provider, err := NewAzureAccessTokenProvider(settings, &azcredentials.AadCurrentUserCredentials{}, true)
			if err != nil {
				t.Fatal("could not initialize SDK current-user token provider")
			}

			token, err := provider.GetAccessToken(ctx, []string{armScope})
			if tc.wantRejection {
				if err == nil || token != "" {
					t.Fatal("expected Entra to reject the ID-token assertion without issuing a token")
				}
				if !strings.Contains(err.Error(), idTokenRejected) {
					t.Fatal("OBO exchange failed without the expected Entra code AADSTS240002")
				}
				hint := "add the '" + tc.app.ClientID + "/.default' scope to the Entra ID login scopes"
				if !strings.Contains(err.Error(), hint) || !strings.Contains(err.Error(), "sign out of Grafana and sign in again") {
					t.Fatal("SDK error is missing the configured client-ID login scope or sign-in hint")
				}
				return
			}
			if err != nil && strings.Contains(err.Error(), idTokenRejected) {
				t.Fatal("OBO exchange unexpectedly failed with Entra code AADSTS240002")
			}
			if err != nil || token == "" {
				t.Fatal("OBO exchange did not return an ARM access token")
			}
			assertARMSubscription(t, ctx, client, token, fixture.ExpectedSubscriptionID)
		})
	}
}

func isolatedCurrentUserIntegrationClient(t *testing.T) *http.Client {
	t.Helper()
	// The production constructor uses process-wide defaults. Run these cases
	// serially with fresh caches and clients, and suppress SDK diagnostics.
	oldCache, oldClient, oldLogger := azureTokenCache, http.DefaultClient, backend.Logger
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true) // Avoid credential-bearing HTTP/2 frame dumps via GODEBUG.
	client := &http.Client{
		Transport:     &http.Transport{Protocols: protocols}, // Direct HTTPS; no environment proxy.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	azureTokenCache, http.DefaultClient, backend.Logger = NewConcurrentTokenCache(), client, log.NewNullLogger()
	t.Cleanup(func() {
		client.CloseIdleConnections()
		azureTokenCache, http.DefaultClient, backend.Logger = oldCache, oldClient, oldLogger
	})
	return client
}

func assertARMSubscription(t *testing.T, ctx context.Context, client *http.Client, token, expectedID string) {
	t.Helper()
	for next := "https://" + armHost + "/subscriptions?api-version=2022-12-01"; next != ""; {
		endpoint, err := url.Parse(next)
		if err != nil || endpoint.Scheme != "https" || endpoint.Host != armHost || endpoint.User != nil {
			t.Fatal("ARM returned an invalid subscriptions page URL")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			t.Fatal("could not construct ARM subscriptions request")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal("ARM subscriptions request failed")
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			t.Fatalf("ARM subscriptions request returned HTTP %d", resp.StatusCode)
		}
		var page struct {
			Value []struct {
				SubscriptionID string `json:"subscriptionId"`
			} `json:"value"`
			NextLink string `json:"nextLink"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal("could not decode ARM subscriptions response")
		}
		for _, subscription := range page.Value {
			if strings.EqualFold(subscription.SubscriptionID, expectedID) {
				return
			}
		}
		next = page.NextLink
	}
	t.Fatal("ARM did not list the expected subscription")
}

func loadCurrentUserIntegrationConfig(path string) (currentUserIntegrationConfig, error) {
	var fixture currentUserIntegrationConfig
	if strings.TrimSpace(path) == "" {
		return fixture, fmt.Errorf("%s is set but has no path", azureIntegrationConfigEnv)
	}
	const maxBytes = 128 << 10
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return fixture, fmt.Errorf("%s must point to a regular private file (e.g. mode 0600)", azureIntegrationConfigEnv)
	}
	file, err := os.Open(path)
	if err != nil {
		return fixture, fmt.Errorf("could not open %s", azureIntegrationConfigEnv)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Mode().Perm()&0077 != 0 {
		return fixture, fmt.Errorf("%s changed while opening it", azureIntegrationConfigEnv)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return fixture, fmt.Errorf("could not read %s or file exceeds 128 KiB", azureIntegrationConfigEnv)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&fixture) != nil || decoder.Decode(new(any)) != io.EOF {
		return currentUserIntegrationConfig{}, fmt.Errorf("%s must contain one valid fixture JSON object with only documented fields", azureIntegrationConfigEnv)
	}
	return fixture, fixture.validate(time.Now())
}

// This test uses synthetic fixtures and never invokes the token provider.
func TestAzureIntegrationCurrentUserConfig(t *testing.T) {
	const tenant = "00000000-0000-0000-0000-000000000002"
	const legacyApp = "00000000-0000-0000-0000-000000000003"
	assertion := func(audience, scopes string, expiry time.Time) string {
		return testJWT(t, jwt.MapClaims{"aud": audience, "tid": tenant, "scp": scopes, "exp": expiry.Unix()})
	}
	fresh := time.Now().Add(time.Hour)
	valid := currentUserIntegrationConfig{
		TenantID:                 tenant,
		ExpectedSubscriptionID:   "00000000-0000-0000-0000-000000000004",
		ImplicitOff:              currentUserIntegrationApp{ClientID: testClientId, ClientSecret: "not-a-real-secret"},
		ImplicitOn:               currentUserIntegrationApp{ClientID: legacyApp, ClientSecret: "not-a-real-secret"},
		ImplicitOffAccessToken:   assertion("api://"+testClientId, "user_impersonation", fresh),
		ImplicitOffPairedIDToken: assertion(testClientId, "", fresh),
		ImplicitOnFallbackID:     assertion(legacyApp, "", fresh),
		ImplicitOffFallbackID:    assertion(testClientId, "", fresh),
	}
	for _, tc := range []struct {
		name, wantError string
		mode            os.FileMode
		change          func(*currentUserIntegrationConfig)
	}{
		{name: "valid", mode: 0600},
		{name: "public_file", mode: 0644, wantError: "private file"},
		{name: "missing_negative_assertion", mode: 0600, wantError: "implicitOffFallbackIdToken", change: func(c *currentUserIntegrationConfig) {
			c.ImplicitOffFallbackID = ""
		}},
		{name: "wrong_access_audience", mode: 0600, wantError: "expected app audience", change: func(c *currentUserIntegrationConfig) {
			c.ImplicitOffAccessToken = assertion(legacyApp, "user_impersonation", fresh)
		}},
		{name: "expired_legacy_assertion", mode: 0600, wantError: "fresh Entra JWT", change: func(c *currentUserIntegrationConfig) {
			c.ImplicitOnFallbackID = assertion(legacyApp, "", time.Now().Add(-time.Hour))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := valid
			if tc.change != nil {
				tc.change(&fixture)
			}
			data, err := json.Marshal(fixture)
			if err != nil {
				t.Fatal("could not encode synthetic fixture")
			}
			path := filepath.Join(t.TempDir(), "fixture.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal("could not write synthetic fixture")
			}
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal("could not set synthetic fixture mode")
			}
			_, err = loadCurrentUserIntegrationConfig(path)
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("unexpected fixture validation result: %v", err)
			}
		})
	}
}

var integrationUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (c currentUserIntegrationConfig) validate(now time.Time) error {
	for _, field := range []struct{ name, value string }{
		{"tenantId", c.TenantID}, {"expectedSubscriptionId", c.ExpectedSubscriptionID},
		{"implicitOff.clientId", c.ImplicitOff.ClientID}, {"implicitOn.clientId", c.ImplicitOn.ClientID},
	} {
		if !integrationUUID.MatchString(field.value) || field.value == "00000000-0000-0000-0000-000000000000" {
			return fmt.Errorf("fixture field %s must be a nonzero UUID", field.name)
		}
	}
	if strings.EqualFold(c.ImplicitOff.ClientID, c.ImplicitOn.ClientID) {
		return fmt.Errorf("fixture requires different app registrations for implicit off and on")
	}
	if strings.TrimSpace(c.ImplicitOff.ClientSecret) == "" || strings.TrimSpace(c.ImplicitOn.ClientSecret) == "" {
		return fmt.Errorf("fixture requires a client secret for both app registrations")
	}
	if c.ImplicitOffAccessToken == c.ImplicitOffPairedIDToken || c.ImplicitOffAccessToken == c.ImplicitOffFallbackID {
		return fmt.Errorf("implicit-off access and ID tokens must be different assertions")
	}
	for _, field := range []struct {
		name, assertion, clientID string
		accessToken               bool
	}{
		{"implicitOffAccessToken", c.ImplicitOffAccessToken, c.ImplicitOff.ClientID, true},
		{"implicitOffPairedIdToken", c.ImplicitOffPairedIDToken, c.ImplicitOff.ClientID, false},
		{"implicitOnFallbackIdToken", c.ImplicitOnFallbackID, c.ImplicitOn.ClientID, false},
		{"implicitOffFallbackIdToken", c.ImplicitOffFallbackID, c.ImplicitOff.ClientID, false},
	} {
		// Local preflight only: Entra, not this test, authenticates the assertion.
		var claims struct {
			jwt.RegisteredClaims
			Audience string `json:"aud"` // The SDK selects app access tokens using a string audience.
			TenantID string `json:"tid"`
			Scopes   string `json:"scp"`
		}
		parser := jwt.NewParser(jwt.WithValidMethods([]string{"RS256"}))
		parsed, parts, err := parser.ParseUnverified(field.assertion, &claims)
		if err != nil || parsed.Method.Alg() != "RS256" || parts[2] == "" ||
			claims.ExpiresAt == nil || !claims.ExpiresAt.After(now) ||
			(claims.NotBefore != nil && claims.NotBefore.After(now)) || !strings.EqualFold(claims.TenantID, c.TenantID) {
			return fmt.Errorf("fixture field %s must be a fresh Entra JWT for the configured tenant", field.name)
		}
		signature, err := parser.DecodeSegment(parts[2])
		if err != nil || len(signature) == 0 {
			return fmt.Errorf("fixture field %s is missing a JWT signature", field.name)
		}
		if claims.Audience != field.clientID && (!field.accessToken || claims.Audience != "api://"+field.clientID) {
			return fmt.Errorf("fixture field %s must have the expected app audience", field.name)
		}
		if field.accessToken != (strings.TrimSpace(claims.Scopes) != "") {
			return fmt.Errorf("fixture field %s has the wrong token type (delegated access or ID)", field.name)
		}
	}
	return nil
}
