package services

import (
	"strings"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/runtime"
)

func TestMyCnfEngineSpecific(t *testing.T) {
	mysql := myCnf(cnfParams{db: &runtime.Database{Engine: "mysql", Version: "8.4.13", BaseDir: "/b"}, datadir: "/d", socket: "/s", port: 10001})
	for _, want := range []string{"mysqlx = OFF", "innodb_redo_log_capacity", "port = 10001", "bind-address = 127.0.0.1"} {
		if !strings.Contains(mysql, want) {
			t.Errorf("mysql cnf missing %q", want)
		}
	}
	maria := myCnf(cnfParams{db: &runtime.Database{Engine: "mariadb", Version: "11.4.10", BaseDir: "/b"}, datadir: "/d", socket: "/s"})
	if strings.Contains(maria, "mysqlx") || !strings.Contains(maria, "skip-networking") {
		t.Errorf("mariadb cnf wrong:\n%s", maria)
	}
	old := myCnf(cnfParams{db: &runtime.Database{Engine: "mysql", Version: "8.0.20"}})
	if strings.Contains(old, "innodb_redo_log_capacity") {
		t.Error("redo log capacity must not be set before 8.0.30")
	}
}

func TestVersionAtLeast(t *testing.T) {
	if !versionAtLeast("8.0.30", "8.0.30") || !versionAtLeast("9.1.0", "8.0.30") || versionAtLeast("8.0.29", "8.0.30") {
		t.Fatal("versionAtLeast wrong")
	}
}
