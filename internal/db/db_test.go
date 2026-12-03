package db

import (
	"strings"
	"testing"
)

func TestReturnsRows(t *testing.T) {
	for _, q := range []string{
		"SELECT 1",
		"  select * from wp_posts",
		"(SELECT 1) UNION (SELECT 2)",
		"/* leading comment */ SELECT 1",
		"-- line comment\n# hash comment\nWITH cte AS (SELECT 1) SELECT * FROM cte",
		"SHOW TABLES",
		"DESCRIBE wp_posts",
		"DESC wp_posts",
		"EXPLAIN SELECT 1",
		"VALUES ROW(1, 2)",
		"TABLE wp_posts",
	} {
		if !returnsRows(q) {
			t.Errorf("returnsRows(%q) = false, want true", q)
		}
	}
	for _, q := range []string{
		"",
		"   ",
		"-- only comment",
		"/* unterminated",
		"UPDATE wp_options SET option_value = 'x'",
		"DELETE FROM wp_posts",
		"INSERT INTO wp_posts VALUES ()",
		"SELECTION foo",
		"WITHOUT foo",
		"TABLESPACE foo",
	} {
		if returnsRows(q) {
			t.Errorf("returnsRows(%q) = true, want false", q)
		}
	}
}

func TestHasExecutableComment(t *testing.T) {
	for q, want := range map[string]bool{
		"SELECT 1":                                              false,
		"/* plain */ SELECT 1":                                  false,
		"SELECT /*+ MAX_EXECUTION_TIME(1) */ 1":                 false,
		"/*!SET @@GLOBAL.general_log = */ (SELECT 1)":           true,
		"/*!80000 SET @@GLOBAL.max_connections = */ (SELECT 9)": true,
		"/*M!SET @@GLOBAL.general_log = */ (SELECT 1)":          true,
		"SELECT 1 /* x */ /*!, 2 */":                            true,
	} {
		if got := hasExecutableComment(q); got != want {
			t.Errorf("hasExecutableComment(%q) = %v, want %v", q, got, want)
		}
	}
}

func TestReadOnlyRejectsExecutableComments(t *testing.T) {
	// Rejected before any connection is attempted, so no server is needed.
	_, err := Query(t.Context(), ForSocket("/nonexistent.sock"), "/*!SET @@GLOBAL.general_log = */ (SELECT 1)", true, 10)
	if err == nil || !strings.Contains(err.Error(), "executable comments") {
		t.Fatalf("err = %v, want executable comment rejection", err)
	}
}
