package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"sweetshop/internal/application"
	postgres "sweetshop/internal/repository/postgres"
)

const catalogUsage = `Usage:
  shopctl catalog import --source PATH --mapping PATH --report-dir PATH [--dry-run]
  shopctl catalog import --source PATH --mapping PATH --report-dir PATH --apply \
    --expected-plan-hash HASH --disposable-target DATABASE --staff-email EMAIL

Dry run is the default. --mapping names the frozen mapping-manifest.json;
product-mapping.csv and manual-review.csv must be beside it. The full source
and mapping are verified before optional --source-ids ID,ID selects a batch.
Only an attested shop_test_<24 hex> database owned by the dedicated test role
is accepted. Apply also requires APP_MODE=demo or development and schema 022.
No migrations run automatically. August data is for disposable validation only.
`

func catalogCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "import" {
		fmt.Fprint(stderr, catalogUsage)
		return exitUsage
	}
	flags := flag.NewFlagSet("catalog import", flag.ContinueOnError)
	flags.SetOutput(stderr)
	source := flags.String("source", "", "approved normalized source JSON")
	mapping := flags.String("mapping", "", "approved mapping-manifest.json")
	reportDir := flags.String("report-dir", "", "output evidence directory")
	dryRun := flags.Bool("dry-run", true, "read-only planning (default)")
	apply := flags.Bool("apply", false, "explicitly authorize disposable application")
	expected := flags.String("expected-plan-hash", "", "required deterministic plan hash")
	target := flags.String("disposable-target", "", "required exact attested test database name")
	staffEmail := flags.String("staff-email", "", "active authorized staff actor")
	sourceIDs := flags.String("source-ids", "", "explicit comma-separated small validation batch")
	timeout := flags.Duration("timeout", 10*time.Minute, "overall timeout")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, catalogUsage)
			return exitOK
		}
		return exitUsage
	}
	explicitDry := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "dry-run" {
			explicitDry = true
		}
	})
	if flags.NArg() != 0 || *source == "" || *mapping == "" || *reportDir == "" || *timeout <= 0 || (!*apply && !*dryRun) || (*apply && explicitDry && *dryRun) || (*apply && (*expected == "" || *target == "" || *staffEmail == "")) {
		fmt.Fprint(stderr, catalogUsage)
		return exitUsage
	}
	ds, err := application.LoadCatalogImport(*source, *mapping)
	if err != nil {
		fmt.Fprintln(stderr, "catalog input rejected:", err)
		return exitUsage
	}
	if *sourceIDs != "" {
		ds, err = application.SelectCatalogImportBatch(ds, strings.Split(*sourceIDs, ","))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitUsage
		}
	}
	env, err := loadEnvironment()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if *apply && env.mode != "demo" && env.mode != "development" {
		fmt.Fprintln(stderr, "catalog apply requires APP_MODE=demo or development")
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, env.config)
	if err != nil {
		fmt.Fprintln(stderr, "catalog database configuration rejected")
		return exitFailure
	}
	defer pool.Close()
	store := postgres.New(pool)
	if err := store.VerifyCatalogImportTarget(ctx, *target); err != nil {
		fmt.Fprintln(stderr, "catalog target rejected: verified disposable database required")
		return exitFailure
	}
	status, err := env.migrator(nil).Status(ctx, pool)
	if err != nil || !status.Current() {
		fmt.Fprintln(stderr, "catalog schema is not current; migrate separately")
		return exitFailure
	}
	importer := application.NewCatalogImporter(store)
	plan, err := importer.Plan(ctx, ds)
	if err != nil {
		fmt.Fprintln(stderr, "catalog planning failed:", err)
		return exitFailure
	}
	if *apply && plan.Hash != *expected {
		fmt.Fprintln(stderr, "catalog plan hash mismatch; regenerate and review dry run")
		return exitConflict
	}
	if err := application.WriteCatalogImportReports(*reportDir, plan); err != nil {
		fmt.Fprintln(stderr, "cannot write catalog reports")
		return exitFailure
	}
	if *apply {
		credential, err := store.FindStaffByEmail(ctx, strings.TrimSpace(*staffEmail))
		if err != nil || credential.Disabled {
			fmt.Fprintln(stderr, "staff-email must name an active staff account")
			return exitUsage
		}
		if err := importer.Apply(ctx, ds, *expected, *target, credential.Staff); err != nil {
			fmt.Fprintln(stderr, "catalog apply failed; regenerate plan to reconcile durable bindings:", err)
			return exitFailure
		}
	}
	_ = json.NewEncoder(stdout).Encode(struct {
		PlanHash string         `json:"planHash"`
		Target   string         `json:"target"`
		Applied  bool           `json:"applied"`
		Summary  map[string]int `json:"summary"`
	}{plan.Hash, plan.Target, *apply, plan.Summary})
	if plan.Summary["conflict"] > 0 || plan.Summary["requires_review"] > 0 {
		return exitConflict
	}
	return exitOK
}
