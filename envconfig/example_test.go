package envconfig_test

import (
	"fmt"
	"net/netip"
	"time"

	"github.com/tphakala/ruori/envconfig"
	"github.com/tphakala/ruori/policy"
)

func ExampleLoad() {
	vars := map[string]string{
		"INVENTORY_HOSTNAME":     "ipam.example.com",
		"INVENTORY_ACCESS":       "write",
		"INVENTORY_READ_ONLY":    "false",
		"INVENTORY_ALLOWED_NETS": "10.0.0.0/8, 192.0.2.0/33",
		"INVENTORY_TIMEOUT":      "30",
	}
	getenv := func(name string) string { return vars[name] } // os.Getenv in a server

	var (
		host     string
		timeout  time.Duration
		level    policy.Access
		readOnly *bool
		nets     []netip.Prefix
		token    string
	)
	err := envconfig.Load(getenv, func(e *envconfig.Env) {
		host = e.String(e.First("INVENTORY_HOST", "INVENTORY_HOSTNAME"), "localhost")
		timeout = e.Duration("INVENTORY_TIMEOUT", 30*time.Second, time.Second)
		level = e.Parse("INVENTORY_ACCESS", 0, "read, write or full", policy.ParseAccess)
		if e.IsSet("INVENTORY_READ_ONLY") {
			readOnly = new(e.Bool("INVENTORY_READ_ONLY", true))
		}
		nets = e.ParseList("INVENTORY_ALLOWED_NETS", "a CIDR prefix", netip.ParsePrefix)
		e.Require("INVENTORY_TOKEN", "INVENTORY_TOKEN_FILE")
		token = e.Token("INVENTORY_TOKEN")
	})
	fmt.Println(host, timeout, level, *readOnly, nets, token == "")
	fmt.Println(err)
	// Output:
	// ipam.example.com 30s write false [] true
	// INVENTORY_TIMEOUT: want a duration such as 30s or 5m, at least 1s
	// INVENTORY_ALLOWED_NETS: entry 2: want a CIDR prefix
	// INVENTORY_TOKEN: required, or set INVENTORY_TOKEN_FILE
}
