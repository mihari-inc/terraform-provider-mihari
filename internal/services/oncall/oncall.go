// Package oncall implements the on-call schedule resource and data source
// (`/v1/on-call/schedules`).
//
// The resource manages a schedule and every rotation of it, on call
// together (ADR 0034, ADR 0041), each rotation keyed by its name. Escalation
// policies page "whoever is on call" by targeting the schedule's ID.
package oncall

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Resources lists the resources of this package.
func Resources() []func() resource.Resource {
	return []func() resource.Resource{
		NewOnCallScheduleResource,
	}
}

// DataSources lists the data sources of this package.
func DataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewOnCallScheduleDataSource,
	}
}
