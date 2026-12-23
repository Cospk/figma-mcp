package doctor_test

import (
	"strings"
	"testing"

	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/doctor"
)

func TestDoctorReportWhenHubOffline(t *testing.T) {
	cfg := config.ForBaseDir(t.TempDir())
	report := doctor.Check(cfg)

	if report.HubRunning {
		t.Fatal("expected HubRunning=false when no hub is running")
	}
	formatted := report.String()
	if !strings.Contains(formatted, "offline") && !strings.Contains(formatted, "not running") {
		t.Fatalf("expected offline hint in report, got:\n%s", formatted)
	}
}
