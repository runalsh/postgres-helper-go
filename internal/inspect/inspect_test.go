package inspect

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseTableName(t *testing.T) {
	tests := []struct {
		in      string
		schema  string
		table   string
		wantErr bool
	}{
		{in: "users", schema: "public", table: "users"},
		{in: "app.orders", schema: "app", table: "orders"},
		{in: `"my_schema"."MyTable"`, schema: "my_schema", table: "MyTable"},
		{in: "  public.items  ", schema: "public", table: "items"},
		{in: "", wantErr: true},
		{in: "   ", wantErr: true},
		{in: "a.b.c", wantErr: true},
		{in: ".table", wantErr: true},
		{in: "schema.", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			sc, tbl, err := ParseTableName(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.schema, sc)
			assert.Equal(t, tc.table, tbl)
		})
	}
}
