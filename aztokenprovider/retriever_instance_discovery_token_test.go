package aztokenprovider

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/grafana/grafana-azure-sdk-go/v2/azcredentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	discoveryTestTenantID = "7dcf1d1a-4ec0-41f2-ac29-c1538a698bc4"
	discoveryTestClientID = "1af7c188-e5b6-4f96-81b8-911761bdd459"
	discoveryTestScope    = "https://management.custom.example/.default"
)

// customCloudEntra stands in for both the custom cloud's authority and the
// Microsoft instance discovery endpoint, recording whether discovery was asked.
type customCloudEntra struct {
	mu        sync.Mutex
	discovery int
	tokens    int
}

func (f *customCloudEntra) discoveryRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.discovery
}

func (f *customCloudEntra) tokenRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokens
}

func (f *customCloudEntra) Do(req *http.Request) (*http.Response, error) {
	respond := func(status int, body string) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
	base := "https://login.custom.example/" + discoveryTestTenantID
	switch {
	case strings.HasSuffix(req.URL.Path, "/discovery/instance"):
		f.mu.Lock()
		f.discovery++
		f.mu.Unlock()
		return respond(200, `{"tenant_discovery_endpoint":"`+base+`/v2.0/.well-known/openid-configuration","api-version":"1.1","metadata":[{"preferred_network":"login.custom.example","preferred_cache":"login.custom.example","aliases":["login.custom.example"]}]}`)
	case req.URL.Host != "login.custom.example":
		return respond(404, `{}`)
	case strings.HasSuffix(req.URL.Path, "/oauth2/v2.0/token"):
		f.mu.Lock()
		f.tokens++
		f.mu.Unlock()
		return respond(200, `{"token_type":"Bearer","expires_in":3600,"ext_expires_in":3600,"access_token":"custom-cloud-token"}`)
	case strings.Contains(req.URL.Path, "openid-configuration"):
		return respond(200, `{"token_endpoint":"`+base+`/oauth2/v2.0/token","authorization_endpoint":"`+base+`/oauth2/v2.0/authorize","issuer":"`+base+`/v2.0"}`)
	default:
		return respond(404, `{}`)
	}
}

// selfSignedCertificate returns a PEM certificate and PKCS#8 private key.
func selfSignedCertificate(t *testing.T) (string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "instance-discovery-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	privateKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return string(cert), string(privateKey)
}

func TestInstanceDiscoveryDuringTokenAcquisition(t *testing.T) {
	cert, privateKey := selfSignedCertificate(t)

	newRetriever := map[string]func(t *testing.T, disableInstanceDiscovery bool, entra *customCloudEntra) TokenRetriever{
		"client secret": func(t *testing.T, disableInstanceDiscovery bool, entra *customCloudEntra) TokenRetriever {
			result, err := getClientSecretTokenRetriever(settingsWithCustomCloud(t, disableInstanceDiscovery), &azcredentials.AzureClientSecretCredentials{
				AzureCloud:   "CustomCloud",
				TenantId:     discoveryTestTenantID,
				ClientId:     discoveryTestClientID,
				ClientSecret: "0416d95e-8af8-472c-aaa3-15c93c46080a",
			})
			require.NoError(t, err)
			result.(*clientSecretTokenRetriever).clientOptions = azcore.ClientOptions{Transport: entra}
			return result
		},
		"client certificate": func(t *testing.T, disableInstanceDiscovery bool, entra *customCloudEntra) TokenRetriever {
			result, err := getClientCertificateTokenRetriever(settingsWithCustomCloud(t, disableInstanceDiscovery), &azcredentials.AzureClientCertificateCredentials{
				AzureCloud:        "CustomCloud",
				TenantId:          discoveryTestTenantID,
				ClientId:          discoveryTestClientID,
				CertificateFormat: "pem",
				ClientCertificate: cert,
				PrivateKey:        privateKey,
			})
			require.NoError(t, err)
			result.(*clientCertificateTokenRetriever).clientOptions = azcore.ClientOptions{Transport: entra}
			return result
		},
	}

	for name, build := range newRetriever {
		t.Run(name, func(t *testing.T) {
			t.Run("skips discovery when disabled", func(t *testing.T) {
				entra := &customCloudEntra{}
				retriever := build(t, true, entra)
				require.NoError(t, retriever.Init())

				token, err := retriever.GetAccessToken(context.Background(), []string{discoveryTestScope})
				require.NoError(t, err)

				assert.Equal(t, "custom-cloud-token", token.Token)
				assert.Equal(t, 1, entra.tokenRequests())
				assert.Zero(t, entra.discoveryRequests(), "no instance discovery request should be made")
			})

			t.Run("performs discovery by default", func(t *testing.T) {
				entra := &customCloudEntra{}
				retriever := build(t, false, entra)
				require.NoError(t, retriever.Init())

				token, err := retriever.GetAccessToken(context.Background(), []string{discoveryTestScope})
				require.NoError(t, err)

				assert.Equal(t, "custom-cloud-token", token.Token)
				assert.Equal(t, 1, entra.tokenRequests())
				assert.NotZero(t, entra.discoveryRequests(), "an instance discovery request should be made")
			})
		})
	}
}
