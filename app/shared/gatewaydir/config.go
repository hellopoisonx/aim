// Package gatewaydir is the etcd-backed directory of gateway nodes. A gateway
// publishes its node ID and the address core must dial; core watches the same
// prefix and keeps one gRPC client per live node.
//
// Entries are leased: a node that dies without deregistering disappears from
// the directory once its lease expires.
package gatewaydir

import "strings"

// DefaultPrefix is the etcd key prefix shared by every deployment that does
// not override it.
const DefaultPrefix = "aim/gateway/nodes"

const defaultLeaseSeconds = 10

// Conf is the etcd connection and key layout shared by the publisher (gateway)
// and the subscriber (core).
type Conf struct {
	// Hosts are the etcd client endpoints, e.g. ["etcd:2379"]. An empty list
	// disables the directory on both sides.
	Hosts []string `json:",optional"`
	// Prefix overrides DefaultPrefix.
	Prefix string `json:",optional"`
	// LeaseSeconds is the TTL of a published entry; the publisher keeps it
	// alive for as long as the process runs.
	LeaseSeconds int `json:",optional"`
}

// IsConfigured reports whether the directory is enabled.
func (c Conf) IsConfigured() bool {
	return len(c.Hosts) > 0
}

func (c Conf) prefix() string {
	prefix := c.Prefix
	if prefix == "" {
		prefix = DefaultPrefix
	}

	return strings.TrimSuffix(prefix, "/") + "/"
}

func (c Conf) leaseSeconds() int64 {
	if c.LeaseSeconds <= 0 {
		return defaultLeaseSeconds
	}

	return int64(c.LeaseSeconds)
}

// Key returns the etcd key holding nodeID's address.
func (c Conf) Key(nodeID string) string {
	return c.prefix() + nodeID
}

// NodeID returns the node ID stored at key, and false when key lies outside the
// configured prefix.
func (c Conf) NodeID(key string) (string, bool) {
	prefix := c.prefix()
	if !strings.HasPrefix(key, prefix) {
		return "", false
	}

	nodeID := strings.TrimPrefix(key, prefix)

	return nodeID, nodeID != ""
}
