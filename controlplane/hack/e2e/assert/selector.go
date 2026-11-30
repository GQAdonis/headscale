package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/yaml"
)

// serviceMonitor is the part of a monitoring.coreos.com/v1 ServiceMonitor
// that decides which Services it scrapes.
type serviceMonitor struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Spec struct {
		Selector          metav1.LabelSelector `json:"selector"`
		NamespaceSelector struct {
			Any        bool     `json:"any"`
			MatchNames []string `json:"matchNames"`
		} `json:"namespaceSelector"`
	} `json:"spec"`
}

type serviceList struct {
	Items []struct {
		Metadata struct {
			Name      string            `json:"name"`
			Namespace string            `json:"namespace"`
			Labels    map[string]string `json:"labels"`
		} `json:"metadata"`
	} `json:"items"`
}

// selectServices returns "namespace/name" of every Service sm selects,
// with the Prometheus Operator's semantics: the label selector, and the
// namespace selector (any, matchNames, or the ServiceMonitor's own
// namespace when neither is set).
func selectServices(sm serviceMonitor, svcs serviceList) ([]string, error) {
	sel, err := metav1.LabelSelectorAsSelector(&sm.Spec.Selector)
	if err != nil {
		return nil, fmt.Errorf("convert selector: %w", err)
	}

	nsAllowed := func(ns string) bool {
		switch {
		case sm.Spec.NamespaceSelector.Any:
			return true
		case len(sm.Spec.NamespaceSelector.MatchNames) > 0:
			return slices.Contains(sm.Spec.NamespaceSelector.MatchNames, ns)
		default:
			return ns == sm.Metadata.Namespace
		}
	}

	out := []string{}

	for _, s := range svcs.Items {
		if nsAllowed(s.Metadata.Namespace) && sel.Matches(labels.Set(s.Metadata.Labels)) {
			out = append(out, s.Metadata.Namespace+"/"+s.Metadata.Name)
		}
	}

	slices.Sort(out)

	return out, nil
}

// runMonitorSelect: stdin is `kubectl get svc -A -o json`; prints one
// selected "namespace/name" per line. With -expect / -reject it asserts
// membership.
func runMonitorSelect(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("monitor-select", flag.ContinueOnError)
	smPath := fs.String("servicemonitor", "", "ServiceMonitor YAML (deploy/components/monitoring/servicemonitor.yaml).")
	expect := fs.String("expect", "", "Comma-separated namespace/name that must be selected.")
	reject := fs.String("reject", "", "Comma-separated namespace/name that must not be selected.")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	raw, err := readFileBounded(*smPath)
	if err != nil {
		return err
	}

	var sm serviceMonitor
	if err := yaml.Unmarshal(raw, &sm); err != nil {
		return fmt.Errorf("parse ServiceMonitor: %w", err)
	}

	if sm.Kind != "ServiceMonitor" {
		return fmt.Errorf("%s is not a ServiceMonitor", *smPath)
	}

	in, err := readAllBounded(stdin)
	if err != nil {
		return err
	}

	var svcs serviceList
	if err := json.Unmarshal(in, &svcs); err != nil {
		return fmt.Errorf("parse Service list: %w", err)
	}

	selected, err := selectServices(sm, svcs)
	if err != nil {
		return err
	}

	for _, s := range selected {
		if err := writeResult(stdout, "%v\n", s); err != nil {
			return err
		}
	}

	for _, e := range splitKeys(*expect) {
		if !slices.Contains(selected, e) {
			return fmt.Errorf("%w: %s is not selected", errViolated, e)
		}
	}

	for _, r := range splitKeys(*reject) {
		if slices.Contains(selected, r) {
			return fmt.Errorf("%w: %s is selected", errViolated, r)
		}
	}

	return nil
}
