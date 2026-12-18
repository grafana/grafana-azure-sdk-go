package azsettings

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetCustomCloudsReadsDisableInstanceDiscovery(t *testing.T) {
	settings := &AzureSettings{}
	err := settings.SetCustomClouds(`[
		{"name":"Disabled","displayName":"Disabled","aadAuthority":"https://login.one.example/","disableInstanceDiscovery":true,"properties":{}},
		{"name":"Unset","displayName":"Unset","aadAuthority":"https://login.two.example/","properties":{}}
	]`)
	require.NoError(t, err)

	disabled, err := settings.GetCloud("Disabled")
	require.NoError(t, err)
	assert.True(t, disabled.DisableInstanceDiscovery)

	unset, err := settings.GetCloud("Unset")
	require.NoError(t, err)
	assert.False(t, unset.DisableInstanceDiscovery)
}

// Instance discovery stays on for the clouds Microsoft runs: their
// authorities are the ones it validates.
func TestPredefinedCloudsKeepInstanceDiscovery(t *testing.T) {
	settings := &AzureSettings{}
	for _, name := range []string{AzurePublic, AzureChina, AzureUSGovernment} {
		cloud, err := settings.GetCloud(name)
		require.NoError(t, err)
		assert.False(t, cloud.DisableInstanceDiscovery, name)
	}
}
