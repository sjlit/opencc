package archtest

import (
	"os/exec"
	"strings"
	"testing"
)

const module = "github.com/sjlit/opencc/"

// listDeps returns all transitive dependencies of one internal package,
// stripped to import paths.
func listDeps(t *testing.T, pkg string) []string {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", module+pkg)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps %s: %v", pkg, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return lines
}

func assertNoDeps(t *testing.T, pkg string, banned []string) {
	t.Helper()
	deps := listDeps(t, pkg)
	set := make(map[string]struct{}, len(deps))
	for _, dep := range deps {
		set[dep] = struct{}{}
	}
	for _, b := range banned {
		if _, ok := set[module+b]; ok {
			t.Errorf("%s must not depend on %s", pkg, b)
		}
	}
}

func TestStoreDoesNotDependOnRuntimePackages(t *testing.T) {
	assertNoDeps(t, "internal/store", []string{
		"internal/esl",
		"internal/telephony",
		"internal/acd",
		"internal/ivr",
		"internal/cdr/pipeline",
		"internal/cdr/sqlstore",
		"internal/cdr/chstore",
		"internal/cdr/annotationlookup",
		"internal/clickhouse",
		"internal/delivery",
		"internal/spool",
		"internal/events",
		"internal/push",
		"internal/lease",
		"internal/directory",
	})
}

func TestAdaptersDoNotDependOnPersistenceOrAuthRuntime(t *testing.T) {
	assertNoDeps(t, "internal/push", []string{"internal/auth", "internal/store", "internal/config"})
	assertNoDeps(t, "internal/auth", []string{"internal/store", "internal/app", "internal/httpapi", "internal/esl", "internal/telephony"})
	assertNoDeps(t, "internal/fsxml", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/recording/meta", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/registration", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/gatewayreload", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/noderecovery", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/configsync", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/flowservice", []string{"internal/store", "internal/app", "internal/httpapi", "internal/ivr", "internal/telephony"})
	assertNoDeps(t, "internal/queueservice", []string{"internal/store", "internal/app", "internal/httpapi", "internal/ivr", "internal/telephony"})
	assertNoDeps(t, "internal/dispositionservice", []string{"internal/store", "internal/app", "internal/httpapi", "internal/ivr"})
	assertNoDeps(t, "internal/monitorservice", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/confignotify", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/realtime/projector", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/reports", []string{"internal/store", "internal/telephony", "internal/esl", "internal/httpapi"})
	assertNoDeps(t, "internal/agentstate", []string{"internal/store", "internal/app", "internal/httpapi"})
	assertNoDeps(t, "internal/httpapi", []string{
		"internal/store",
		"internal/ivr",
		"internal/cdr/sqlstore",
		"internal/cdr/chstore",
		"internal/cdr/pipeline",
	})
}

func TestTelephonyRuntimeIsNotPulledIntoPureConsumers(t *testing.T) {
	heavy := []string{
		"internal/telephony",
		"internal/telephony/runtime",
		"internal/telephony/control",
		"internal/telephony/monitor",
		"internal/telephony/recording",
	}
	for _, pkg := range []string{
		"internal/httpapi",
		"internal/dispositionservice",
		"internal/monitorservice",
		"internal/agentstate",
		"internal/realtime/projector",
		"internal/cdr/pipeline",
	} {
		assertNoDeps(t, pkg, heavy)
	}
}

func TestInfrastructurePackagesDoNotDependOnConfig(t *testing.T) {
	assertNoDeps(t, "internal/logger", []string{"internal/config"})
	assertNoDeps(t, "internal/clickhouse", []string{"internal/config"})
}

func TestEventsSplitGenericAndBusinessSchema(t *testing.T) {
	assertNoDeps(t, "internal/events", []string{
		"internal/realtime/schema",
		"internal/realtime/projector",
		"internal/telephony",
		"internal/store",
		"internal/config",
		"internal/httpapi",
	})
	assertNoDeps(t, "internal/realtime/schema", []string{
		"internal/telephony",
		"internal/store",
		"internal/app",
		"internal/httpapi",
		"internal/realtime/projector",
	})
	assertNoDeps(t, "internal/realtime/projector", []string{
		"internal/store",
		"internal/app",
		"internal/httpapi",
	})
}

func TestStatePackagesAreSplitAndIndependent(t *testing.T) {
	for _, pkg := range []string{"internal/lease", "internal/directory"} {
		assertNoDeps(t, pkg, []string{"internal/store", "internal/app", "internal/httpapi"})
	}
	assertNoDeps(t, "internal/lease", []string{"internal/directory"})
	assertNoDeps(t, "internal/directory", []string{"internal/lease"})
}

func TestCDRWorkflowDoesNotDependOnStoreOrTransport(t *testing.T) {
	assertNoDeps(t, "internal/cdr/workflow", []string{
		"internal/store",
		"internal/app",
		"internal/httpapi",
		"internal/esl",
		"internal/telephony",
		"internal/acd",
		"internal/ivr",
	})
}

func TestPhaseBAdaptersAndBootstrapBoundaries(t *testing.T) {
	assertNoDeps(t, "internal/cdr/ingest", []string{
		"internal/store",
		"internal/app",
		"internal/httpapi",
	})
	assertNoDeps(t, "internal/esl/channelquery", []string{
		"internal/store",
		"internal/app",
		"internal/httpapi",
		"internal/cdr",
	})
	assertNoDeps(t, "internal/bootstrap", []string{
		"internal/app",
		"internal/httpapi",
	})
	assertNoDeps(t, "internal/lifecycle", []string{
		"internal/app",
		"internal/httpapi",
		"internal/store",
		"internal/config",
		"internal/telephony",
	})
}

func TestCDRAdaptersDoNotDependOnStoreRootOrRuntime(t *testing.T) {
	for _, pkg := range []string{"internal/cdr/sqlstore", "internal/cdr/chstore"} {
		assertNoDeps(t, pkg, []string{
			"internal/store",
			"internal/app",
			"internal/httpapi",
			"internal/esl",
			"internal/telephony",
			"internal/acd",
			"internal/ivr",
			"internal/cdr/pipeline",
		})
	}
}

func TestPureModelPackagesDoNotDependOnRuntimeOrStorage(t *testing.T) {
	banned := []string{
		"internal/store",
		"internal/app",
		"internal/httpapi",
		"internal/esl",
		"internal/telephony",
		"internal/acd",
		"internal/ivr",
		"internal/cdr/pipeline",
		"internal/reports",
		"internal/delivery",
		"internal/spool",
		"internal/events",
		"internal/config",
		"internal/logger",
	}
	for _, pkg := range []string{
		"internal/cdr",
		"internal/audit",
		"internal/calendar",
		"internal/callerlist",
		"internal/cdr/query",
		"internal/configstate",
		"internal/disposition",
		"internal/flow",
		"internal/identity",
		"internal/pagination",
		"internal/queue",
		"internal/recording",
		"internal/reports/facts",
		"internal/routing",
	} {
		assertNoDeps(t, pkg, banned)
	}
}

func TestCDRModelDoesNotImportDatabaseDrivers(t *testing.T) {
	deps := listDeps(t, "internal/cdr")
	for _, dep := range deps {
		if strings.Contains(dep, "go-sql-driver/mysql") ||
			strings.Contains(dep, "gorm.io") ||
			strings.Contains(dep, "clickhouse") {
			t.Errorf("internal/cdr must not depend on database driver %s", dep)
		}
	}
}

func TestAppIsOnlyImportedByCommands(t *testing.T) {
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}}|{{.Imports}}", module+"internal/...", module+"cmd/...")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list imports: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		path, imports, ok := strings.Cut(line, "|")
		if !ok || !strings.HasPrefix(path, module+"internal/") {
			continue
		}
		for _, imp := range strings.Fields(strings.Trim(imports, "[]")) {
			if imp == module+"internal/app" {
				t.Errorf("%s must not import internal/app (only cmd may compose it)", path)
			}
		}
	}
}
