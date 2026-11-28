package main

import "github.com/iits-consulting/otc-prometheus-exporter/grafana"

// quotaDashboard returns the hand-crafted dashboard for project quotas
// (otc_quota_used / otc_quota_limit). Quotas are not CES metrics, so they are
// not covered by the documentation-based generator.
func quotaDashboard() grafana.DashboardConfig {
	usageThresholds := []grafana.Threshold{
		{Color: "green", Value: 0},
		{Color: "orange", Value: 80},
		{Color: "red", Value: 90},
	}

	// Only quotas with a limit series are included: unlimited quotas (-1)
	// have none, so the division drops them.
	usage := `100 * otc_quota_used / otc_quota_limit`

	usageOf := func(service, title string) grafana.PanelConfig {
		return grafana.PanelConfig{
			Title:      title,
			Unit:       "percent",
			Type:       grafana.TimeSeries,
			Expr:       `100 * otc_quota_used{service="` + service + `"} / otc_quota_limit{service="` + service + `"}`,
			Legend:     "{{resource}}",
			Thresholds: usageThresholds,
		}
	}

	return grafana.DashboardConfig{
		Title: "QUOTA - Project Quotas",
		UID:   "otc-quota",
		Sections: []grafana.PanelSection{
			{Title: "Overview", Panels: []grafana.PanelConfig{
				{Title: "Quotas above 80%", Unit: "short", Type: grafana.Stat,
					Expr:       `count((` + usage + `) > 80) or vector(0)`,
					Legend:     "Quotas",
					Thresholds: []grafana.Threshold{{Color: "green", Value: 0}, {Color: "orange", Value: 1}}},
				{Title: "Quotas above 90%", Unit: "short", Type: grafana.Stat,
					Expr:       `count((` + usage + `) > 90) or vector(0)`,
					Legend:     "Quotas",
					Thresholds: []grafana.Threshold{{Color: "green", Value: 0}, {Color: "red", Value: 1}}},
			}},
			{Title: "Usage", Panels: []grafana.PanelConfig{
				{Title: "Quota Usage (%)", Unit: "percent", Type: grafana.Table,
					Expr:       `sort_desc(` + usage + `)`,
					Legend:     "{{service}} {{resource}}",
					Thresholds: usageThresholds},
				{Title: "Top 10 Quotas by Usage", Unit: "percent", Type: grafana.TimeSeries,
					Expr:       `topk(10, ` + usage + `)`,
					Legend:     "{{service}} {{resource}}",
					Thresholds: usageThresholds},
			}},
			{Title: "By Service", Panels: []grafana.PanelConfig{
				usageOf("ecs", "ECS Quota Usage"),
				usageOf("evs", "EVS Quota Usage"),
				usageOf("vpc", "VPC Quota Usage"),
			}},
		},
	}
}
