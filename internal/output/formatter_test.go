package output

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runalsh/postgres-helper-go/internal/db"
)

func TestParseFormat(t *testing.T) {
	f, err := ParseFormat("")
	require.NoError(t, err)
	assert.Equal(t, FormatTable, f)

	f, err = ParseFormat("JSON")
	require.NoError(t, err)
	assert.Equal(t, FormatJSON, f)

	f, err = ParseFormat("csv")
	require.NoError(t, err)
	assert.Equal(t, FormatCSV, f)

	_, err = ParseFormat("xml")
	require.Error(t, err)
}

func TestWriteResult_Table(t *testing.T) {
	res := &db.QueryResult{
		Columns:  []string{"id", "name"},
		Rows:     [][]any{{1, "alice"}, {2, nil}},
		HasRows:  true,
		Duration: 2 * time.Millisecond,
	}

	var buf bytes.Buffer
	err := WriteResult(&buf, res, FormatTable)
	require.NoError(t, err)
	out := buf.String()
	assert.Contains(t, out, "id")
	assert.Contains(t, out, "name")
	assert.Contains(t, out, "alice")
	assert.Contains(t, out, "NULL")
	assert.Contains(t, out, "(2 rows")
}

func TestWriteResult_CommandNoRows(t *testing.T) {
	res := &db.QueryResult{
		CommandTag:   "CREATE TABLE",
		RowsAffected: 0,
		HasRows:      false,
		Duration:     time.Millisecond,
	}

	var buf bytes.Buffer
	err := WriteResult(&buf, res, FormatTable)
	require.NoError(t, err)
	assert.Contains(t, buf.String(), "OK (CREATE TABLE, rows affected: 0")
}

func TestWriteResult_JSON(t *testing.T) {
	res := &db.QueryResult{
		Columns:      []string{"id", "active"},
		Rows:         [][]any{{42, true}},
		RowsAffected: 1,
		CommandTag:   "SELECT 1",
		HasRows:      true,
		Duration:     time.Millisecond,
	}

	var buf bytes.Buffer
	err := WriteResult(&buf, res, FormatJSON)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &decoded))
	assert.Equal(t, "SELECT 1", decoded["command_tag"])
	rows := decoded["rows"].([]any)
	require.Len(t, rows, 1)
	row0 := rows[0].(map[string]any)
	assert.Equal(t, float64(42), row0["id"])
	assert.Equal(t, true, row0["active"])
}

func TestWriteResult_CSV(t *testing.T) {
	res := &db.QueryResult{
		Columns:  []string{"col1", "col2"},
		Rows:     [][]any{{"a,b", 123}},
		HasRows:  true,
		Duration: time.Millisecond,
	}

	var buf bytes.Buffer
	err := WriteResult(&buf, res, FormatCSV)
	require.NoError(t, err)
	assert.Equal(t, "col1,col2\n\"a,b\",123\n", buf.String())
}

func TestWriteResult_Errors(t *testing.T) {
	var buf bytes.Buffer
	err := WriteResult(&buf, nil, FormatTable)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nil query result")

	err = WriteResult(&buf, &db.QueryResult{}, Format("xml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}
