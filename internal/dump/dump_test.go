package dump

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQuotingAndLiterals(t *testing.T) {
	assert.Equal(t, `"my""table"`, QuoteIdent(`my"table`))
	assert.Equal(t, `"public"."users"`, QuoteQualified("public", "users"))
	assert.Equal(t, `'it''s ok'`, QuoteLiteral("it's ok"))

	assert.Equal(t, "NULL", FormatSQLLiteral(nil))
	assert.Equal(t, "true", FormatSQLLiteral(true))
	assert.Equal(t, "false", FormatSQLLiteral(false))
	assert.Equal(t, "42", FormatSQLLiteral(int64(42)))
	assert.Equal(t, "3.14", FormatSQLLiteral(3.14))
	assert.Equal(t, `'\xdeadbeef'`, FormatSQLLiteral([]byte{0xde, 0xad, 0xbe, 0xef}))
	assert.Equal(t, `'a''b'`, FormatSQLLiteral("a'b"))
}

func TestNormalizeTableFilters(t *testing.T) {
	m, err := normalizeTableFilters([]string{"users", "app.orders"})
	require.NoError(t, err)
	assert.True(t, m["public.users"])
	assert.True(t, m["app.orders"])

	_, err = normalizeTableFilters([]string{"bad.table.name"})
	require.Error(t, err)
}
