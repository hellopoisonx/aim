package gatewaydir

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfKeyLayout(t *testing.T) {
	t.Parallel()

	conf := Conf{}
	require.Equal(t, "aim/gateway/nodes/", conf.prefix())
	require.Equal(t, "aim/gateway/nodes/gw-1", conf.Key("gw-1"))
	require.Equal(t, int64(defaultLeaseSeconds), conf.leaseSeconds())

	custom := Conf{Prefix: "custom/nodes", LeaseSeconds: 30}
	require.Equal(t, "custom/nodes/gw-1", custom.Key("gw-1"))
	require.Equal(t, int64(30), custom.leaseSeconds())
}

func TestConfNodeID(t *testing.T) {
	t.Parallel()

	conf := Conf{}

	nodeID, ok := conf.NodeID("aim/gateway/nodes/gw-1")
	require.True(t, ok)
	require.Equal(t, "gw-1", nodeID)

	_, ok = conf.NodeID("aim/other/gw-1")
	require.False(t, ok, "a key outside the prefix is not a node")

	_, ok = conf.NodeID("aim/gateway/nodes/")
	require.False(t, ok, "an empty node id is not a node")
}

func TestConfIsConfigured(t *testing.T) {
	t.Parallel()

	require.False(t, Conf{}.IsConfigured())
	require.True(t, Conf{Hosts: []string{"etcd:2379"}}.IsConfigured())
}
