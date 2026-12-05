package sqlsplit

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSplit_SimpleStatements(t *testing.T) {
	got := Split("SELECT 1; SELECT 2;")
	want := []string{"SELECT 1", "SELECT 2"}
	require.Len(t, got, 2)
	assert.True(t, reflect.DeepEqual(got, want), "got %v", got)
}

func TestSplit_TrailingSemicolonOptional(t *testing.T) {
	got := Split("SELECT 1")
	assert.Equal(t, []string{"SELECT 1"}, got)
}

func TestSplit_SemicolonInsideStringLiteral(t *testing.T) {
	got := Split("SELECT 'a;b' AS v; SELECT 'c;d;e' AS w;")
	require.Len(t, got, 2)
	assert.Contains(t, got[0], "'a;b'")
	assert.Contains(t, got[1], "'c;d;e'")
}

func TestSplit_EscapedQuotes(t *testing.T) {
	got := Split("SELECT 'it''s; fine' AS v;")
	require.Len(t, got, 1)
	assert.Equal(t, "SELECT 'it''s; fine' AS v", got[0])
}

func TestSplit_SemicolonInsideDoubleQuotedIdentifier(t *testing.T) {
	got := Split(`SELECT "col;name" FROM t;`)
	require.Len(t, got, 1)
	assert.Equal(t, `SELECT "col;name" FROM t`, got[0])
}

func TestSplit_DollarQuotedStrings(t *testing.T) {
	got := Split("SELECT $$body; with; semicolons$$ AS v; SELECT 2;")
	require.Len(t, got, 2)
	assert.Equal(t, "SELECT $$body; with; semicolons$$ AS v", got[0])

	got2 := Split("SELECT $fn$BEGIN x := 1; END;$fn$ AS v;")
	require.Len(t, got2, 1)
	assert.Equal(t, "SELECT $fn$BEGIN x := 1; END;$fn$ AS v", got2[0])
}

func TestSplit_FunctionDefinition(t *testing.T) {
	script := `
CREATE OR REPLACE FUNCTION inc(v int) RETURNS int AS $$
BEGIN
  RETURN v + 1;
END;
$$ LANGUAGE plpgsql;

SELECT inc(1);
`
	got := Split(script)
	require.Len(t, got, 2)
	assert.Contains(t, got[0], "CREATE OR REPLACE FUNCTION inc")
	assert.Contains(t, got[0], "RETURN v + 1;")
	assert.Equal(t, "SELECT inc(1)", got[1])
}

func TestSplit_LineComments(t *testing.T) {
	script := "-- leading comment; with semicolon\nSELECT 1;\n-- another\nSELECT 2; -- trailing\n"
	got := Split(script)
	require.Len(t, got, 2)
	assert.Equal(t, "SELECT 1", got[0])
	assert.Equal(t, "SELECT 2", got[1])
}

func TestSplit_BlockComments(t *testing.T) {
	script := "/* block; comment */ SELECT 1; /* multi\nline; comment */ SELECT 2;"
	got := Split(script)
	require.Len(t, got, 2)
}

func TestSplit_NestedBlockComments(t *testing.T) {
	script := "/* outer /* inner; tricky */ still outer; */ SELECT 1;"
	got := Split(script)
	require.Len(t, got, 1)
	assert.Equal(t, "SELECT 1", got[0])
}

func TestSplit_EmptyAndCommentsOnly(t *testing.T) {
	assert.Empty(t, Split(""))
	assert.Empty(t, Split("   \n\t  "))
	assert.Empty(t, Split("-- just a comment"))
	assert.Empty(t, Split("/* only block */"))
	assert.Empty(t, Split(";;;\n;\n"))
}

func TestSplit_MixedScript(t *testing.T) {
	script := `
-- schema setup
CREATE TABLE users (
  id serial PRIMARY KEY,
  name text NOT NULL
);

INSERT INTO users (name) VALUES ('a;b'), ('c');

/* final check */
SELECT count(*) FROM users;
`
	got := Split(script)
	require.Len(t, got, 3)
	assert.True(t, hasPrefix(got[0], "CREATE TABLE users"))
	assert.True(t, hasPrefix(got[1], "INSERT INTO users"))
	assert.True(t, hasPrefix(got[2], "SELECT count(*)"))
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
