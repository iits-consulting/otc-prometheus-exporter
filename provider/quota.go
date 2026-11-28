package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	golangsdk "github.com/opentelekomcloud/gophertelekomcloud"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack/compute/v2/extensions/limits"
	dto "github.com/prometheus/client_model/go"

	"github.com/iits-consulting/otc-prometheus-exporter/otcclient"
)

// QuotaProvider reports project quotas (limit and current usage) for ECS, EVS
// and VPC. CES has no quota metrics, so this provider only uses service APIs.
//
// Every quota becomes two series with the labels service and resource:
//   - otc_quota_limit: the quota; not reported when OTC returns -1 (unlimited)
//   - otc_quota_used:  how much of it is currently in use; not reported when
//     OTC returns a negative value (it does so for some EVS snapshot entries)
//
// The three services are queried independently. A failing service is logged
// and skipped so the others are still reported; the scrape only fails when
// all of them fail.
type QuotaProvider struct{}

func (p *QuotaProvider) Namespace() string { return "SYS.QUOTA" }

// quotaEntry is one quota of one service, before conversion to metrics.
type quotaEntry struct {
	Service  string
	Resource string
	Used     float64
	Limit    float64 // -1 means unlimited
}

func (p *QuotaProvider) Collect(ctx context.Context, client *otcclient.Client) ([]*dto.MetricFamily, error) {
	// This provider has no CES metrics — it only uses service APIs.
	// When ShouldEnrich is false (enrich=false query param), it returns no data.
	if !ShouldEnrich(ctx) {
		return nil, nil
	}

	sources := []struct {
		service string
		fetch   func(*otcclient.Client) ([]quotaEntry, error)
	}{
		{"ecs", fetchECSQuotas},
		{"evs", fetchEVSQuotas},
		{"vpc", fetchVPCQuotas},
	}

	var entries []quotaEntry
	var errs []error
	for _, s := range sources {
		got, err := s.fetch(client)
		if err != nil {
			client.Logger.Warn("quota query failed", "service", s.service, "error", err.Error())
			errs = append(errs, fmt.Errorf("%s: %w", s.service, err))
			continue
		}
		entries = append(entries, got...)
	}

	if len(errs) == len(sources) {
		return nil, fmt.Errorf("querying quotas: %w", errors.Join(errs...))
	}

	client.Logger.Debug("service API completed", "namespace", "SYS.QUOTA", "quotas", len(entries))

	return convertQuotasToMetrics(entries), nil
}

// fetchECSQuotas reads the compute limits (instances, vCPUs, RAM, server groups).
func fetchECSQuotas(client *otcclient.Client) ([]quotaEntry, error) {
	computeClient, err := client.ComputeV2()
	if err != nil {
		return nil, fmt.Errorf("compute client: %w", err)
	}
	l, err := limits.Get(computeClient, nil).Extract()
	if err != nil {
		return nil, fmt.Errorf("getting compute limits: %w", err)
	}
	if l == nil {
		return nil, errors.New("empty compute limits response")
	}
	return ecsQuotaEntries(l.Absolute), nil
}

func ecsQuotaEntries(a limits.Absolute) []quotaEntry {
	return []quotaEntry{
		{Service: "ecs", Resource: "instances", Used: float64(a.TotalInstancesUsed), Limit: float64(a.MaxTotalInstances)},
		{Service: "ecs", Resource: "cores", Used: float64(a.TotalCoresUsed), Limit: float64(a.MaxTotalCores)},
		{Service: "ecs", Resource: "ram_mb", Used: float64(a.TotalRAMUsed), Limit: float64(a.MaxTotalRAMSize)},
		{Service: "ecs", Resource: "server_groups", Used: float64(a.TotalServerGroupsUsed), Limit: float64(a.MaxServerGroups)},
	}
}

// fetchEVSQuotas reads the block storage quota set with usage. The response is
// parsed generically because, next to the totals (volumes, gigabytes,
// snapshots, ...), OTC returns one entry per disk type (e.g. volumes_SSD).
func fetchEVSQuotas(client *otcclient.Client) ([]quotaEntry, error) {
	blockClient, err := client.BlockStorageV2()
	if err != nil {
		return nil, fmt.Errorf("block storage client: %w", err)
	}
	url := blockClient.ServiceURL("os-quota-sets", blockClient.ProjectID) + "?usage=True"
	var body struct {
		QuotaSet map[string]json.RawMessage `json:"quota_set"`
	}
	if _, err := blockClient.Get(url, &body, &golangsdk.RequestOpts{OkCodes: []int{200}}); err != nil {
		return nil, fmt.Errorf("getting EVS quota set: %w", err)
	}
	return evsQuotaEntries(body.QuotaSet), nil
}

func evsQuotaEntries(quotaSet map[string]json.RawMessage) []quotaEntry {
	keys := make([]string, 0, len(quotaSet))
	for k := range quotaSet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var entries []quotaEntry
	for _, k := range keys {
		// per_volume_gigabytes is a size cap for a single disk, not a pool
		// that fills up, so it has no meaningful usage.
		if strings.HasPrefix(k, "per_volume_gigabytes") {
			continue
		}
		var u struct {
			InUse *float64 `json:"in_use"`
			Limit *float64 `json:"limit"`
		}
		// Non-usage fields (e.g. "id") don't unmarshal into the struct; skip them.
		if err := json.Unmarshal(quotaSet[k], &u); err != nil || u.InUse == nil || u.Limit == nil {
			continue
		}
		entries = append(entries, quotaEntry{Service: "evs", Resource: k, Used: *u.InUse, Limit: *u.Limit})
	}
	return entries
}

// vpcQuotaResponse is the body of GET /v1/{project_id}/quotas.
type vpcQuotaResponse struct {
	Quotas struct {
		Resources []struct {
			Type  string  `json:"type"`
			Used  float64 `json:"used"`
			Quota float64 `json:"quota"`
		} `json:"resources"`
	} `json:"quotas"`
}

// fetchVPCQuotas reads the network quotas (VPCs, subnets, security groups and
// rules, EIPs, bandwidths, VPC peerings, ...).
func fetchVPCQuotas(client *otcclient.Client) ([]quotaEntry, error) {
	vpcClient, err := client.NetworkV1()
	if err != nil {
		return nil, fmt.Errorf("vpc client: %w", err)
	}
	var body vpcQuotaResponse
	if _, err := vpcClient.Get(vpcClient.ServiceURL(vpcClient.ProjectID, "quotas"), &body, &golangsdk.RequestOpts{OkCodes: []int{200}}); err != nil {
		return nil, fmt.Errorf("getting VPC quotas: %w", err)
	}
	return vpcQuotaEntries(body), nil
}

func vpcQuotaEntries(body vpcQuotaResponse) []quotaEntry {
	entries := make([]quotaEntry, 0, len(body.Quotas.Resources))
	for _, r := range body.Quotas.Resources {
		entries = append(entries, quotaEntry{Service: "vpc", Resource: r.Type, Used: r.Used, Limit: r.Quota})
	}
	return entries
}

// convertQuotasToMetrics creates the otc_quota_used and otc_quota_limit
// families. Unlimited quotas (-1) get a used series but no limit series, so
// usage ratios are only computed for quotas that can actually run out.
// Negative usage values mean "unknown" and are dropped.
func convertQuotasToMetrics(entries []quotaEntry) []*dto.MetricFamily {
	if len(entries) == 0 {
		return nil
	}

	used := make([]*dto.Metric, 0, len(entries))
	limit := make([]*dto.Metric, 0, len(entries))
	for _, e := range entries {
		labels := map[string]string{"service": e.Service, "resource": e.Resource}
		if e.Used >= 0 {
			used = append(used, NewGaugeMetric(e.Used, labels))
		}
		if e.Limit >= 0 {
			limit = append(limit, NewGaugeMetric(e.Limit, labels))
		}
	}

	return []*dto.MetricFamily{
		NewGaugeMetricFamily("otc_quota_used", used),
		NewGaugeMetricFamily("otc_quota_limit", limit),
	}
}
