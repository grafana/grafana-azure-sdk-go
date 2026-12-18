package aztokenprovider

import (
	"testing"

	"github.com/grafana/grafana-azure-sdk-go/v2/azcredentials"
	"github.com/grafana/grafana-azure-sdk-go/v2/azsettings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// settingsWithCustomCloud returns settings holding a custom cloud whose
// authority Microsoft Entra doesn't know, as an Azure emulator's would be.
func settingsWithCustomCloud(t *testing.T, disableInstanceDiscovery bool) *azsettings.AzureSettings {
	t.Helper()
	settings := &azsettings.AzureSettings{Cloud: azsettings.AzurePublic}
	settings.CustomCloudList = []*azsettings.AzureCloudSettings{{
		Name:                     "CustomCloud",
		DisplayName:              "Custom Cloud",
		AadAuthority:             "https://login.custom.example/",
		DisableInstanceDiscovery: disableInstanceDiscovery,
		Properties:               map[string]string{"resourceManager": "https://management.custom.example"},
	}}
	return settings
}

func TestClientSecretTokenRetriever_DisableInstanceDiscovery(t *testing.T) {
	credentials := func(cloud, authority string) *azcredentials.AzureClientSecretCredentials {
		return &azcredentials.AzureClientSecretCredentials{
			AzureCloud:   cloud,
			Authority:    authority,
			TenantId:     "7dcf1d1a-4ec0-41f2-ac29-c1538a698bc4",
			ClientId:     "1af7c188-e5b6-4f96-81b8-911761bdd459",
			ClientSecret: "0416d95e-8af8-472c-aaa3-15c93c46080a",
		}
	}

	t.Run("is taken from the cloud", func(t *testing.T) {
		result, err := getClientSecretTokenRetriever(settingsWithCustomCloud(t, true), credentials("CustomCloud", ""))
		require.NoError(t, err)
		retriever := result.(*clientSecretTokenRetriever)
		assert.Equal(t, "https://login.custom.example/", retriever.cloudConf.ActiveDirectoryAuthorityHost)
		assert.True(t, retriever.disableInstanceDiscovery)
		require.NoError(t, retriever.Init())
	})

	t.Run("is off when the cloud leaves it unset", func(t *testing.T) {
		result, err := getClientSecretTokenRetriever(settingsWithCustomCloud(t, false), credentials("CustomCloud", ""))
		require.NoError(t, err)
		assert.False(t, result.(*clientSecretTokenRetriever).disableInstanceDiscovery)
	})

	t.Run("is off for a predefined cloud", func(t *testing.T) {
		result, err := getClientSecretTokenRetriever(settingsWithCustomCloud(t, true), credentials(azsettings.AzurePublic, ""))
		require.NoError(t, err)
		assert.False(t, result.(*clientSecretTokenRetriever).disableInstanceDiscovery)
	})

	t.Run("is off when the credentials name their own authority", func(t *testing.T) {
		// The cloud isn't consulted for an explicit authority, so neither is
		// its flag.
		result, err := getClientSecretTokenRetriever(settingsWithCustomCloud(t, true), credentials("CustomCloud", "https://another.example/"))
		require.NoError(t, err)
		retriever := result.(*clientSecretTokenRetriever)
		assert.Equal(t, "https://another.example/", retriever.cloudConf.ActiveDirectoryAuthorityHost)
		assert.False(t, retriever.disableInstanceDiscovery)
	})

	t.Run("is part of the cache key", func(t *testing.T) {
		enabled, err := getClientSecretTokenRetriever(settingsWithCustomCloud(t, false), credentials("CustomCloud", ""))
		require.NoError(t, err)
		disabled, err := getClientSecretTokenRetriever(settingsWithCustomCloud(t, true), credentials("CustomCloud", ""))
		require.NoError(t, err)
		assert.NotEqual(t, enabled.GetCacheKey("mt"), disabled.GetCacheKey("mt"))
	})
}

func TestClientCertificateTokenRetriever_DisableInstanceDiscovery(t *testing.T) {
	credentials := func(cloud, authority string) *azcredentials.AzureClientCertificateCredentials {
		return &azcredentials.AzureClientCertificateCredentials{
			AzureCloud:        cloud,
			Authority:         authority,
			TenantId:          "7dcf1d1a-4ec0-41f2-ac29-c1538a698bc4",
			ClientId:          "1af7c188-e5b6-4f96-81b8-911761bdd459",
			CertificateFormat: "pem",
			ClientCertificate: "-----BEGIN CERTIFICATE-----\nFAKE\n-----END CERTIFICATE-----",
			PrivateKey:        "-----BEGIN PRIVATE KEY-----\nFAKE\n-----END PRIVATE KEY-----",
		}
	}

	t.Run("is taken from the cloud", func(t *testing.T) {
		result, err := getClientCertificateTokenRetriever(settingsWithCustomCloud(t, true), credentials("CustomCloud", ""))
		require.NoError(t, err)
		retriever := result.(*clientCertificateTokenRetriever)
		assert.Equal(t, "https://login.custom.example/", retriever.cloudConf.ActiveDirectoryAuthorityHost)
		assert.True(t, retriever.disableInstanceDiscovery)
	})

	t.Run("is off when the cloud leaves it unset", func(t *testing.T) {
		result, err := getClientCertificateTokenRetriever(settingsWithCustomCloud(t, false), credentials("CustomCloud", ""))
		require.NoError(t, err)
		assert.False(t, result.(*clientCertificateTokenRetriever).disableInstanceDiscovery)
	})

	t.Run("is off for a predefined cloud", func(t *testing.T) {
		result, err := getClientCertificateTokenRetriever(settingsWithCustomCloud(t, true), credentials(azsettings.AzurePublic, ""))
		require.NoError(t, err)
		assert.False(t, result.(*clientCertificateTokenRetriever).disableInstanceDiscovery)
	})

	t.Run("is off when the credentials name their own authority", func(t *testing.T) {
		result, err := getClientCertificateTokenRetriever(settingsWithCustomCloud(t, true), credentials("CustomCloud", "https://another.example/"))
		require.NoError(t, err)
		assert.False(t, result.(*clientCertificateTokenRetriever).disableInstanceDiscovery)
	})

	t.Run("is part of the cache key", func(t *testing.T) {
		enabled, err := getClientCertificateTokenRetriever(settingsWithCustomCloud(t, false), credentials("CustomCloud", ""))
		require.NoError(t, err)
		disabled, err := getClientCertificateTokenRetriever(settingsWithCustomCloud(t, true), credentials("CustomCloud", ""))
		require.NoError(t, err)
		assert.NotEqual(t, enabled.GetCacheKey("mt"), disabled.GetCacheKey("mt"))
	})
}

// Disabling discovery without an authority would let azidentity fall back to
// AZURE_AUTHORITY_HOST or the public cloud with discovery skipped.
func TestDisableInstanceDiscoveryRequiresAnAuthority(t *testing.T) {
	settingsWithoutAuthority := func(t *testing.T, disableInstanceDiscovery bool) *azsettings.AzureSettings {
		settings := settingsWithCustomCloud(t, disableInstanceDiscovery)
		settings.CustomCloudList[0].AadAuthority = ""
		return settings
	}

	t.Run("client secret", func(t *testing.T) {
		credentials := &azcredentials.AzureClientSecretCredentials{AzureCloud: "CustomCloud", TenantId: "t", ClientId: "c", ClientSecret: "s"}

		_, err := getClientSecretTokenRetriever(settingsWithoutAuthority(t, true), credentials)
		assert.ErrorContains(t, err, "aadAuthority")

		_, err = getClientSecretTokenRetriever(settingsWithoutAuthority(t, false), credentials)
		assert.NoError(t, err)
	})

	t.Run("client certificate", func(t *testing.T) {
		credentials := &azcredentials.AzureClientCertificateCredentials{AzureCloud: "CustomCloud", TenantId: "t", ClientId: "c", CertificateFormat: "pem"}

		_, err := getClientCertificateTokenRetriever(settingsWithoutAuthority(t, true), credentials)
		assert.ErrorContains(t, err, "aadAuthority")

		_, err = getClientCertificateTokenRetriever(settingsWithoutAuthority(t, false), credentials)
		assert.NoError(t, err)
	})
}
