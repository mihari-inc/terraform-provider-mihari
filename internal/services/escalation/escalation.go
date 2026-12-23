// Package escalation implements the escalation policy resource and data
// source (`/v1/escalation-policies`): the ladder of steps Mihari pages when a
// monitor, heartbeat or telemetry alert rule attached to the policy fails.
//
// A step pages its targets (a page step), tests a rule and, when its
// condition holds, hands the incident to another policy, runs one then lets
// the ladder go on, or stops the escalation (a rule step), or holds the
// policy's runbook and pages nobody (a runbook step, one per policy at most).
package escalation

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Resources lists the resources of this package.
func Resources() []func() resource.Resource {
	return []func() resource.Resource{
		NewEscalationPolicyResource,
	}
}

// DataSources lists the data sources of this package.
func DataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewEscalationPolicyDataSource,
	}
}
