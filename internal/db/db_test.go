package db

import "testing"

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
