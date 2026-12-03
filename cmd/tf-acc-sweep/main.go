// Command tf-acc-sweep deletes the leftovers of crashed acceptance runs: every
// resource named "tf-acc-..." and created more than an hour ago, in the
// organisation FIVENINES_API_KEY belongs to.
//
//	TF_ACC=1 FIVENINES_API_KEY=... go run ./cmd/tf-acc-sweep [-dry-run]
//
// It is gated on TF_ACC like the suite itself, so a key that happens to be
// exported never makes it delete anything. The prefix and the age are constants
// in internal/sweep, not flags. Point it at the dedicated acceptance
// organisation only.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/sweep"
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("tf-acc-sweep", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dryRun := flags.Bool("dry-run", false, "list what would be deleted, delete nothing")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	if getenv("TF_ACC") == "" {
		fmt.Fprintln(stderr, "tf-acc-sweep: TF_ACC is not set; refusing to touch a live organisation")
		return 2
	}
	apiKey := getenv("FIVENINES_API_KEY")
	if apiKey == "" {
		fmt.Fprintln(stderr, "tf-acc-sweep: FIVENINES_API_KEY is not set")
		return 2
	}
	baseURL := getenv("FIVENINES_BASE_URL")
	if baseURL == "" {
		baseURL = "https://fivenines.io"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	c := client.NewClient(baseURL, apiKey)

	// Name the organisation before touching it, so every run's log says which
	// one it swept. A key that cannot even read its organisation is refused.
	org, _, err := c.GetOrganization(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "tf-acc-sweep: cannot identify the organisation behind FIVENINES_API_KEY at %s: %v\n", baseURL, err)
		return 1
	}
	fmt.Fprintf(stdout, "tf-acc-sweep: organisation %q (slug %s, id %d) at %s\n", org.DisplayName, org.Slug, org.ID, baseURL)

	res := sweep.Sweep(ctx, c, time.Now(), *dryRun)

	verb := "deleted"
	if *dryRun {
		verb = "would delete"
	}
	for _, item := range res.Deleted {
		fmt.Fprintf(stdout, "%s %s\n", verb, item)
	}
	for _, item := range res.TooYoung {
		fmt.Fprintf(stdout, "kept (younger than %s) %s\n", sweep.MinAge, item)
	}
	for _, item := range res.Unparseable {
		fmt.Fprintf(stdout, "kept (created_at unreadable) %s\n", item)
	}
	for _, rt := range res.Unavailable {
		fmt.Fprintf(stdout, "skipped %s: not available to this organisation (403)\n", rt)
	}
	for _, err := range res.Errors {
		fmt.Fprintf(stderr, "error: %v\n", err)
	}
	fmt.Fprintf(stdout, "tf-acc-sweep: %s %d, kept %d, errors %d\n",
		verb, len(res.Deleted), len(res.TooYoung)+len(res.Unparseable), len(res.Errors))

	if len(res.Errors) > 0 {
		return 1
	}
	return 0
}
