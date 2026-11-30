// Command checkderpmap is the SC-7 assertion that a tenant's rendered
// ConfigMap uses only the shared DERP region (spec "Tenant DERP map").
//
// It reads one ConfigMap as JSON or YAML on stdin and runs
// hsconfig.CheckDERPConfig, the same check the renderer's unit tests use:
//
//	kubectl -n tenant-alpha get configmap headscale-config -o json \
//	  | (cd controlplane && go run ./hack/checkderpmap -host derp.know-me.tools)
//
// Exit status 0 means exactly one region whose node hostname is -host,
// derp.urls empty and the embedded DERP server disabled; 1 prints why not.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"sigs.k8s.io/yaml"

	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
)

// maxInput bounds stdin; a tenant ConfigMap is a few KiB.
const maxInput = 1 << 20

type configMap struct {
	Kind string            `json:"kind"`
	Data map[string]string `json:"data"`
}

func main() {
	host := flag.String("host", "derp.know-me.tools", "Expected hostname of the only DERP node.")
	flag.Parse()

	if err := run(os.Stdin, *host); err != nil {
		fmt.Fprintln(os.Stderr, "checkderpmap:", err)
		os.Exit(1)
	}

	fmt.Println("checkderpmap: ok, one DERP region at", *host)
}

func run(in io.Reader, host string) error {
	raw, err := io.ReadAll(io.LimitReader(in, maxInput))
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}

	var cm configMap
	if err := yaml.Unmarshal(raw, &cm); err != nil {
		return fmt.Errorf("parse ConfigMap: %w", err)
	}

	if cm.Kind != "ConfigMap" {
		return errors.New("stdin is not a ConfigMap")
	}

	return hsconfig.CheckDERPConfig(cm.Data, host)
}
