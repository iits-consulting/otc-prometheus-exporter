package provider

import (
	"encoding/json"
	"testing"

	"github.com/opentelekomcloud/gophertelekomcloud/openstack/compute/v2/extensions/limits"
	dto "github.com/prometheus/client_model/go"
)

func quotaLabels(m *dto.Metric) (service, resource string) {
	for _, lp := range m.Label {
		switch lp.GetName() {
		case "service":
			service = lp.GetValue()
		case "resource":
			resource = lp.GetValue()
		}
	}
	return service, resource
}

func quotaValues(fam *dto.MetricFamily) map[string]float64 {
	out := make(map[string]float64, len(fam.Metric))
	for _, m := range fam.Metric {
		s, r := quotaLabels(m)
		out[s+"/"+r] = m.Gauge.GetValue()
	}
	return out
}

func TestECSQuotaEntries(t *testing.T) {
	entries := ecsQuotaEntries(limits.Absolute{
		MaxTotalInstances:     200,
		TotalInstancesUsed:    144,
		MaxTotalCores:         2000,
		TotalCoresUsed:        1100,
		MaxTotalRAMSize:       4096000,
		TotalRAMUsed:          2048000,
		MaxServerGroups:       10,
		TotalServerGroupsUsed: 1,
	})

	want := map[string][2]float64{
		"instances":     {144, 200},
		"cores":         {1100, 2000},
		"ram_mb":        {2048000, 4096000},
		"server_groups": {1, 10},
	}
	if len(entries) != len(want) {
		t.Fatalf("expected %d entries, got %d", len(want), len(entries))
	}
	for _, e := range entries {
		w, ok := want[e.Resource]
		if !ok {
			t.Errorf("unexpected resource %q", e.Resource)
			continue
		}
		if e.Service != "ecs" || e.Used != w[0] || e.Limit != w[1] {
			t.Errorf("%s: got service=%s used=%v limit=%v, want ecs %v/%v", e.Resource, e.Service, e.Used, e.Limit, w[0], w[1])
		}
	}
}

func TestEVSQuotaEntries(t *testing.T) {
	raw := `{
		"id": "a4c569bc1e5740f5b11ad394f0a60d91",
		"volumes": {"in_use": 199, "limit": 200, "reserved": 0, "allocated": 0},
		"volumes_SSD": {"in_use": 120, "limit": -1, "reserved": 0, "allocated": 0},
		"gigabytes": {"in_use": 51200, "limit": 102400, "reserved": 0, "allocated": 0},
		"snapshots": {"in_use": 4, "limit": 200, "reserved": 0, "allocated": 0},
		"per_volume_gigabytes": {"in_use": 0, "limit": 32768, "reserved": 0, "allocated": 0}
	}`
	var quotaSet map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &quotaSet); err != nil {
		t.Fatal(err)
	}

	entries := evsQuotaEntries(quotaSet)

	got := make(map[string]quotaEntry, len(entries))
	for _, e := range entries {
		got[e.Resource] = e
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 entries (id and per_volume_gigabytes skipped), got %d: %v", len(got), got)
	}
	if _, ok := got["per_volume_gigabytes"]; ok {
		t.Error("per_volume_gigabytes should be skipped")
	}
	if v := got["volumes"]; v.Used != 199 || v.Limit != 200 || v.Service != "evs" {
		t.Errorf("volumes: got %+v", v)
	}
	if v := got["volumes_SSD"]; v.Limit != -1 {
		t.Errorf("volumes_SSD: expected unlimited (-1), got %+v", v)
	}
}

func TestVPCQuotaEntries(t *testing.T) {
	var body vpcQuotaResponse
	raw := `{"quotas": {"resources": [
		{"type": "vpc", "used": 3, "quota": 5, "min": 0},
		{"type": "publicIp", "used": 12, "quota": 50, "min": 0},
		{"type": "securityGroupRule", "used": 400, "quota": -1, "min": 0}
	]}}`
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}

	entries := vpcQuotaEntries(body)
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if e := entries[1]; e.Service != "vpc" || e.Resource != "publicIp" || e.Used != 12 || e.Limit != 50 {
		t.Errorf("publicIp: got %+v", e)
	}
}

func TestConvertQuotasToMetrics(t *testing.T) {
	families := convertQuotasToMetrics([]quotaEntry{
		{Service: "evs", Resource: "volumes", Used: 199, Limit: 200},
		{Service: "evs", Resource: "volumes_SSD", Used: 120, Limit: -1},
		{Service: "ecs", Resource: "instances", Used: 144, Limit: 200},
		{Service: "evs", Resource: "snapshots_SSD", Used: -1, Limit: -1},
	})

	if len(families) != 2 {
		t.Fatalf("expected 2 families, got %d", len(families))
	}
	if families[0].GetName() != "otc_quota_used" || families[1].GetName() != "otc_quota_limit" {
		t.Fatalf("unexpected family names %q, %q", families[0].GetName(), families[1].GetName())
	}

	used := quotaValues(families[0])
	if _, ok := used["evs/snapshots_SSD"]; ok {
		t.Error("negative usage should not be reported")
	}
	if len(used) != 3 || used["evs/volumes"] != 199 || used["evs/volumes_SSD"] != 120 || used["ecs/instances"] != 144 {
		t.Errorf("unexpected used values: %v", used)
	}

	limit := quotaValues(families[1])
	if len(limit) != 2 {
		t.Fatalf("expected 2 limit series (unlimited skipped), got %d: %v", len(limit), limit)
	}
	if _, ok := limit["evs/volumes_SSD"]; ok {
		t.Error("unlimited quota should have no limit series")
	}
	if limit["evs/volumes"] != 200 {
		t.Errorf("evs/volumes limit: got %v", limit["evs/volumes"])
	}
}

func TestConvertQuotasToMetrics_Empty(t *testing.T) {
	if families := convertQuotasToMetrics(nil); families != nil {
		t.Errorf("expected nil, got %d families", len(families))
	}
}
