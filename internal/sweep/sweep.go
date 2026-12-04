// Package sweep deletes what a crashed acceptance run left behind.
//
// The acceptance suite runs against a dedicated production organisation. A run
// that panics, times out or is cancelled never reaches its destroy step, so its
// monitors, hosts and pages stay behind and count against the plan's limits.
// Sweep removes them, under two guards that are constants rather than flags so
// no invocation can widen them:
//
//   - the name starts with Prefix ("tf-acc-"), the prefix every acceptance test
//     gives what it creates through acctest.RandomWithPrefix;
//   - the resource is at least MinAge old, so a sweep never races a run that is
//     still using what it created.
//
// One exception widens the name guard, and only for webhooks: a webhook created
// without a name is named after its URL, so the suite's unnamed webhook is
// recognised by an example.com URL with a "tf-acc-..." path segment instead
// (see webhookOwned). The age guard still applies.
//
// Anything else is left alone, including a resource whose created_at cannot be
// parsed: the sweeper only deletes what it can prove is an old leftover.
package sweep

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
)

// Prefix is the name prefix that marks a resource as the acceptance suite's.
const Prefix = "tf-acc-"

// MinAge is how old a leftover must be before it is swept.
const MinAge = time.Hour

// Item is one resource the sweeper considered.
type Item struct {
	// Type is the Terraform resource type, e.g. "fivenines_uptime_monitor".
	Type      string
	ID        string
	Name      string
	CreatedAt string

	// owned marks a resource as the suite's on evidence other than the name
	// prefix. Only webhookOwned sets it.
	owned bool
}

func (i Item) String() string {
	return fmt.Sprintf("%s %s %q (created %s)", i.Type, i.ID, i.Name, i.CreatedAt)
}

// Result is what one sweep did.
type Result struct {
	// Deleted holds what was deleted, or what would have been on a dry run.
	Deleted []Item
	// TooYoung holds tf-acc- resources left alone because they are under MinAge.
	TooYoung []Item
	// Unparseable holds tf-acc- resources left alone because their created_at
	// is not a timestamp the sweeper can compare.
	Unparseable []Item
	// Unavailable holds the types the organisation cannot hold at all: their
	// index answered 403 (MQTT on a plan without it). Nothing to sweep there.
	Unavailable []string
	// Errors holds every list or delete failure. One failure does not stop the
	// sweep: the rest of the leftovers are still worth removing.
	Errors []error
}

// kind is one resource type the suite creates: how to list it, and how to
// delete one of it.
type kind struct {
	resourceType string
	list         func(ctx context.Context, c *client.Client) ([]Item, error)
	delete       func(ctx context.Context, c *client.Client, id string) error
}

// kinds is every resource type the acceptance suite creates, in deletion order:
// what references something comes before what it references (a page lists
// monitors, a task and a device point at a host, a host sits in a service or a
// group).
// fivenines_mqtt_topic_monitor is absent on purpose: a topic monitor exists only
// under its broker and the server destroys it with the broker.
//
// A new resource type in the suite has to be added here;
// TestSweeperCoversEveryAcceptanceResource in internal/provider fails until it is.
var kinds = []kind{
	{
		// First: a dashboard's panels point at hosts, monitors, tasks and
		// devices. Deleting one deletes its sections, its panels and its share
		// link with it, so a crashed run's public link dies with the dashboard.
		resourceType: "fivenines_dashboard",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			dashboards, err := c.ListDashboards(ctx)
			items := make([]Item, 0, len(dashboards))
			for _, d := range dashboards {
				name := ""
				if d.Name != nil {
					name = *d.Name
				}
				items = append(items, Item{ID: strconv.FormatInt(d.ID, 10), Name: name, CreatedAt: d.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return err
			}
			return c.DeleteDashboard(ctx, n)
		},
	},
	{
		resourceType: "fivenines_status_page",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			pages, err := c.ListStatusPages(ctx)
			items := make([]Item, 0, len(pages))
			for _, p := range pages {
				items = append(items, Item{ID: strconv.FormatInt(p.ID, 10), Name: p.Name, CreatedAt: p.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return err
			}
			return c.DeleteStatusPage(ctx, n)
		},
	},
	{
		resourceType: "fivenines_task",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			tasks, err := c.ListTasks(ctx, client.TaskListOptions{})
			items := make([]Item, 0, len(tasks))
			for _, t := range tasks {
				items = append(items, Item{ID: t.ID, Name: t.Name, CreatedAt: t.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			return c.DeleteTask(ctx, id)
		},
	},
	{
		resourceType: "fivenines_workflow",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			workflows, err := c.ListWorkflows(ctx, client.WorkflowListOptions{})
			items := make([]Item, 0, len(workflows))
			for _, w := range workflows {
				items = append(items, Item{ID: strconv.FormatInt(w.ID, 10), Name: w.Name, CreatedAt: w.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return err
			}
			return c.DeleteWorkflow(ctx, n)
		},
	},
	{
		resourceType: "fivenines_uptime_monitor",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			monitors, err := c.ListUptimeMonitors(ctx, nil)
			items := make([]Item, 0, len(monitors))
			for _, m := range monitors {
				items = append(items, Item{ID: m.ID, Name: m.Name, CreatedAt: m.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			return c.DeleteUptimeMonitor(ctx, id)
		},
	},
	{
		resourceType: "fivenines_integration",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			integrations, err := c.ListIntegrations(ctx, client.IntegrationListOptions{})
			items := make([]Item, 0, len(integrations))
			for _, i := range integrations {
				items = append(items, Item{
					ID:        strconv.FormatInt(i.ID, 10),
					Name:      i.Name,
					CreatedAt: i.CreatedAt,
					owned:     webhookOwned(i.Type, i.Name),
				})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return err
			}
			return c.DeleteIntegration(ctx, n)
		},
	},
	{
		resourceType: "fivenines_mqtt_broker",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			brokers, err := c.ListMQTTBrokers(ctx)
			items := make([]Item, 0, len(brokers))
			for _, b := range brokers {
				items = append(items, Item{ID: b.ID, Name: b.Name, CreatedAt: b.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			return c.DeleteMQTTBroker(ctx, id)
		},
	},
	{
		resourceType: "fivenines_network_device",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			devices, err := c.ListNetworkDevices(ctx)
			items := make([]Item, 0, len(devices))
			for _, d := range devices {
				items = append(items, Item{ID: d.ID, Name: d.Name, CreatedAt: d.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			// A 202 means the teardown is queued. The sweeper does not wait for
			// it: the next sweep finds the device gone, or deletes it again.
			_, err := c.DeleteNetworkDevice(ctx, id)
			return err
		},
	},
	{
		resourceType: "fivenines_instance",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			instances, err := c.ListInstances(ctx)
			items := make([]Item, 0, len(instances))
			for _, i := range instances {
				// display_name is what the suite sets; hostname comes from an
				// agent, and a test host never has one.
				items = append(items, Item{ID: i.ID, Name: i.DisplayName, CreatedAt: i.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			_, err := c.DeleteInstance(ctx, id)
			return err
		},
	},
	// A host group is a service now, so this sweep also removes the suite's
	// host groups; the host group kind below then finds nothing left of them.
	{
		resourceType: "fivenines_service",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			services, err := c.ListServices(ctx, nil)
			items := make([]Item, 0, len(services))
			for _, s := range services {
				items = append(items, Item{ID: s.ID, Name: s.Name, CreatedAt: s.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			return c.DeleteService(ctx, id)
		},
	},
	{
		resourceType: "fivenines_host_group",
		list: func(ctx context.Context, c *client.Client) ([]Item, error) {
			groups, err := c.ListHostGroups(ctx, nil)
			items := make([]Item, 0, len(groups))
			for _, g := range groups {
				items = append(items, Item{ID: strconv.FormatInt(g.ID, 10), Name: g.Name, CreatedAt: g.CreatedAt})
			}
			return items, err
		},
		delete: func(ctx context.Context, c *client.Client, id string) error {
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return err
			}
			return c.DeleteHostGroup(ctx, n)
		},
	},
}

// ResourceTypes lists the Terraform resource types Sweep covers, plus the ones
// it covers through another kind: a topic monitor goes with its broker, a
// fivenines_alert is a workflow on the server, listed and archived by the
// fivenines_workflow kind, and a dashboard's sections, panels and share link
// go with the dashboard.
func ResourceTypes() []string {
	covered := []string{
		"fivenines_mqtt_topic_monitor", "fivenines_alert",
		"fivenines_dashboard_section", "fivenines_dashboard_visualization", "fivenines_dashboard_share",
	}
	types := make([]string, 0, len(kinds)+len(covered))
	for _, k := range kinds {
		types = append(types, k.resourceType)
	}
	return append(types, covered...)
}

// Sweep deletes every resource whose name starts with Prefix and that was
// created at least MinAge before now. With dryRun it deletes nothing and
// reports what it would have deleted. A list failure skips that type and a
// delete failure skips that resource; both land in Result.Errors.
func Sweep(ctx context.Context, c *client.Client, now time.Time, dryRun bool) Result {
	var res Result
	for _, k := range kinds {
		items, err := k.list(ctx, c)
		// A 403 is an index the organisation's plan does not include. The suite
		// cannot have created anything there either, since the create answers
		// the same 403; the failing tests are what report the missing entitlement.
		if client.IsForbidden(err) {
			res.Unavailable = append(res.Unavailable, k.resourceType)
			continue
		}
		if err != nil {
			res.Errors = append(res.Errors, fmt.Errorf("listing %s: %w", k.resourceType, err))
			continue
		}
		for _, item := range items {
			item.Type = k.resourceType
			if !item.owned && !strings.HasPrefix(item.Name, Prefix) {
				continue
			}
			created, err := time.Parse(time.RFC3339, item.CreatedAt)
			if err != nil {
				res.Unparseable = append(res.Unparseable, item)
				continue
			}
			if now.Sub(created) < MinAge {
				res.TooYoung = append(res.TooYoung, item)
				continue
			}
			if !dryRun {
				// A 404 is a resource already gone: the sweep raced its own test's
				// destroy, or an earlier asynchronous teardown finished.
				if err := k.delete(ctx, c, item.ID); err != nil && !client.IsNotFound(err) {
					res.Errors = append(res.Errors, fmt.Errorf("deleting %s: %w", item, err))
					continue
				}
			}
			res.Deleted = append(res.Deleted, item)
		}
	}
	return res
}

// webhookOwned recognises the webhook TestAccIntegration_webhookNameDefaultsToURL
// creates: no name, so the server names it after its URL,
// https://example.com/hooks/tf-acc-unnamed-<random>, which the server cuts to
// 40 characters ("https://example.com/hooks/tf-acc-unna..."). It has to be a webhook,
// on example.com (a reserved domain no real channel points at), with a path
// segment carrying the prefix.
func webhookOwned(integrationType, name string) bool {
	if integrationType != "WebhookIntegration" {
		return false
	}
	u, err := url.Parse(name)
	if err != nil || u.Scheme != "https" || u.Hostname() != "example.com" {
		return false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if strings.HasPrefix(segment, Prefix) {
			return true
		}
	}
	return false
}
