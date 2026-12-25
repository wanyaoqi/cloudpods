package container_device

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"

	hostapi "yunion.io/x/onecloud/pkg/apis/host"
)

func TestBuildTHeadPpuHamiLocalOrdinals(t *testing.T) {
	for _, test := range []struct {
		name    string
		devices []*hostapi.ContainerIsolatedDevice
		visible string
		memory  []string
		sm      []string
	}{
		{
			name:    "single nonzero physical index",
			devices: []*hostapi.ContainerIsolatedDevice{{Index: 3, MemoryLimit: 4096, SmUtilLimit: 25}},
			visible: "0",
			memory:  []string{"4096"},
			sm:      []string{"25"},
		},
		{
			name: "physical enumeration order",
			devices: []*hostapi.ContainerIsolatedDevice{
				{Index: 7, MemoryLimit: 8192, SmUtilLimit: 50},
				{Index: 3, MemoryLimit: 4096, SmUtilLimit: 25},
			},
			visible: "0,1",
			memory:  []string{"4096", "8192"},
			sm:      []string{"25", "50"},
		},
		{
			name:    "unspecified compute uses full compute",
			devices: []*hostapi.ContainerIsolatedDevice{{Index: 5, MemoryLimit: 4096}},
			visible: "0",
			memory:  []string{"4096"},
			sm:      []string{"100"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			firstDevice := test.devices[0]
			envs, mounts, err := buildTHeadPpuHamiExtraConfigures(test.devices, "/sdk", "/custom/shim", func(string) bool { return true })
			require.NoError(t, err)
			assert.Same(t, firstDevice, test.devices[0])
			values := map[string]string{}
			for _, env := range envs {
				values[env.Key] = env.Value
			}
			assert.Equal(t, test.visible, values["CUDA_VISIBLE_DEVICES"])
			assert.Equal(t, "void", values["NVIDIA_VISIBLE_DEVICES"])
			assert.Equal(t, defaultTHeadPpuHamiLibDir+"/hgml_dlsym_hook.so:"+defaultTHeadPpuHamiLibDir+"/hggc_quota.so", values["LD_PRELOAD"])
			assert.Equal(t, tHeadPpuHamiLedgerDir+"/usage-ledger", values["HGGC_LEDGER_PATH"])
			for ordinal := range test.memory {
				suffix := strconv.Itoa(ordinal)
				assert.Equal(t, test.memory[ordinal], values["HGGC_DEVICE_MEMORY_LIMIT_"+suffix])
				assert.Equal(t, test.sm[ordinal], values["HGGC_DEVICE_SM_LIMIT_"+suffix])
			}
			require.Len(t, mounts, 3)
			assert.Equal(t, "/custom/shim/hgml_dlsym_hook.so", mounts[1].HostPath)
			assert.Equal(t, defaultTHeadPpuHamiLibDir+"/hgml_dlsym_hook.so", mounts[1].ContainerPath)
			assert.True(t, mounts[1].Readonly)
			assert.True(t, mounts[2].Readonly)
		})
	}
}

func TestBuildTHeadPpuHamiRejectsInvalidConfiguration(t *testing.T) {
	for _, devices := range [][]*hostapi.ContainerIsolatedDevice{
		{nil},
		{{Index: -1, MemoryLimit: 4096, SmUtilLimit: 25}},
		{{Index: 0, MemoryLimit: 0, SmUtilLimit: 25}},
		{{Index: 0, MemoryLimit: -1, SmUtilLimit: 25}},
		{{Index: 0, MemoryLimit: 4096, SmUtilLimit: -1}},
		{{Index: 0, MemoryLimit: 4096, SmUtilLimit: 101}},
		{{Index: 3, MemoryLimit: 4096}, {Index: 3, MemoryLimit: 4096}},
		make([]*hostapi.ContainerIsolatedDevice, 65),
	} {
		_, _, err := buildTHeadPpuHamiExtraConfigures(devices, "/sdk", "/shim", func(string) bool { return true })
		require.Error(t, err)
	}
	device := []*hostapi.ContainerIsolatedDevice{{Index: 3, MemoryLimit: 4096, SmUtilLimit: 25}}
	for _, missing := range []string{"/shim/hggc_quota.so", "/shim/hgml_dlsym_hook.so"} {
		_, _, err := buildTHeadPpuHamiExtraConfigures(device, "/sdk", "/shim", func(name string) bool { return name != missing })
		require.Error(t, err)
	}
	_, _, err := buildTHeadPpuHamiExtraConfigures(device, "/sdk", "relative/shim", func(string) bool { return true })
	require.Error(t, err)
	_, _, err = buildTHeadPpuHamiExtraConfigures(device, "/sdk", "/shim", nil)
	require.Error(t, err)
	envs, mounts, err := buildTHeadPpuHamiExtraConfigures(nil, "/sdk", "/shim", nil)
	require.NoError(t, err)
	assert.Empty(t, envs)
	assert.Empty(t, mounts)
}

func TestMergeTHeadPpuHamiEnvs(t *testing.T) {
	existing := []*runtimeapi.KeyValue{
		{Key: "LD_PRELOAD", Value: "/peer.so /hook.so:/peer.so"},
		{Key: "LD_PRELOAD", Value: "/extra.so"},
		{Key: "HGGC_DEVICE_MEMORY_LIMIT", Value: "99999"},
		{Key: "HGGC_DEVICE_MEMORY_LIMIT_7", Value: "99999"},
		{Key: "HGGC_DEVICE_SM_LIMIT_0", Value: "100"},
		{Key: "HGGC_LEDGER_PATH", Value: "/shared-ledger"},
		{Key: "CUDA_VISIBLE_DEVICES", Value: "3"},
		{Key: "LIBHGGC_LOG_LEVEL", Value: "2"},
	}
	injected := []*runtimeapi.KeyValue{
		{Key: "LD_PRELOAD", Value: "/hook.so:/quota.so"},
		{Key: "HGGC_DEVICE_MEMORY_LIMIT_0", Value: "4096"},
		{Key: "HGGC_DEVICE_SM_LIMIT_0", Value: "25"},
		{Key: "HGGC_LEDGER_PATH", Value: "/private-ledger"},
		{Key: "CUDA_VISIBLE_DEVICES", Value: "0"},
	}
	values := map[string]string{}
	for _, env := range mergeTHeadPpuHamiEnvs(existing, injected) {
		_, duplicate := values[env.Key]
		assert.False(t, duplicate, env.Key)
		values[env.Key] = env.Value
	}
	assert.Equal(t, "/hook.so:/quota.so:/peer.so:/extra.so", values["LD_PRELOAD"])
	assert.Equal(t, "4096", values["HGGC_DEVICE_MEMORY_LIMIT_0"])
	assert.Equal(t, "25", values["HGGC_DEVICE_SM_LIMIT_0"])
	assert.Equal(t, "/private-ledger", values["HGGC_LEDGER_PATH"])
	assert.Equal(t, "0", values["CUDA_VISIBLE_DEVICES"])
	assert.Equal(t, "2", values["LIBHGGC_LOG_LEVEL"])
	assert.NotContains(t, values, "HGGC_DEVICE_MEMORY_LIMIT")
	assert.NotContains(t, values, "HGGC_DEVICE_MEMORY_LIMIT_7")
	assert.Equal(t, "/hook.so:/quota.so", injected[0].Value)
}

func TestTHeadPpuHamiLedgerIsolation(t *testing.T) {
	home := t.TempDir()
	prepare := func(ledgerPath string) error {
		if err := os.MkdirAll(filepath.Dir(ledgerPath), 0755); err != nil {
			return err
		}
		file, err := os.OpenFile(ledgerPath, os.O_CREATE|os.O_RDWR, 0666)
		if err != nil {
			return err
		}
		return file.Close()
	}
	paths := map[string]bool{}
	for _, metadata := range []*runtimeapi.ContainerMetadata{
		{Name: "worker", Attempt: 0},
		{Name: "worker", Attempt: 1},
		{Name: "sidecar", Attempt: 0},
	} {
		config := &runtimeapi.ContainerConfig{Metadata: metadata}
		err := prepareTHeadPpuHamiLedger(home, config, prepare)
		require.NoError(t, err)
		require.Len(t, config.Mounts, 1)
		mount := config.Mounts[0]
		assert.Equal(t, tHeadPpuHamiLedgerDir+"/usage-ledger", mount.ContainerPath)
		assert.False(t, mount.Readonly)
		assert.False(t, paths[mount.HostPath])
		paths[mount.HostPath] = true
		ledger := mount.HostPath
		require.NoError(t, os.WriteFile(ledger, []byte("existing usage"), 0600))
		require.NoError(t, prepareTHeadPpuHamiLedger(home, config, prepare))
		content, err := os.ReadFile(ledger)
		require.NoError(t, err)
		assert.Equal(t, "existing usage", string(content))
	}
	for _, config := range []*runtimeapi.ContainerConfig{
		nil,
		{},
		{Metadata: &runtimeapi.ContainerMetadata{}},
		{Metadata: &runtimeapi.ContainerMetadata{Name: ".."}},
		{Metadata: &runtimeapi.ContainerMetadata{Name: "../worker"}},
	} {
		require.Error(t, prepareTHeadPpuHamiLedger(home, config, prepare))
	}
	require.Error(t, prepareTHeadPpuHamiLedger("relative", &runtimeapi.ContainerConfig{Metadata: &runtimeapi.ContainerMetadata{Name: "worker"}}, prepare))
	config := &runtimeapi.ContainerConfig{Metadata: &runtimeapi.ContainerMetadata{Name: "worker"}}
	require.Error(t, prepareTHeadPpuHamiLedger(home, config, func(string) error { return os.ErrPermission }))
	assert.Empty(t, config.Mounts)
}
