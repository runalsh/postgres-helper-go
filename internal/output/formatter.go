package output

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/runalsh/postgres-helper-go/internal/db"
)

// Format defines supported output formats.
type Format string

const (
	FormatTable Format = "table"
	FormatJSON  Format = "json"
	FormatCSV   Format = "csv"
)

// ParseFormat validates and returns a Format.
func ParseFormat(s string) (Format, error) {
	switch Format(strings.ToLower(strings.TrimSpace(s))) {
	case FormatTable, "":
		return FormatTable, nil
	case FormatJSON:
		return FormatJSON, nil
	case FormatCSV:
		return FormatCSV, nil
	default:
		return "", fmt.Errorf("unsupported format %q: must be table, json, or csv", s)
	}
}

// WriteResult formats and writes QueryResult to w.
func WriteResult(w io.Writer, res *db.QueryResult, format Format) error {
	if res == nil {
		return fmt.Errorf("nil query result")
	}
	switch format {
	case FormatJSON:
		return writeJSON(w, res)
	case FormatCSV:
		return writeCSV(w, res)
	case FormatTable, "":
		return writeTable(w, res)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}
}

func writeTable(w io.Writer, res *db.QueryResult) error {
	if !res.HasRows {
		_, err := fmt.Fprintf(w, "OK (%s, rows affected: %d, %s)\n", res.CommandTag, res.RowsAffected, res.Duration.Round(1000))
		return err
	}

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, strings.Join(res.Columns, "\t")); err != nil {
		return err
	}

	seps := make([]string, len(res.Columns))
	for i, col := range res.Columns {
		seps[i] = strings.Repeat("-", max(len(col), 3))
	}
	if _, err := fmt.Fprintln(tw, strings.Join(seps, "\t")); err != nil {
		return err
	}

	for _, row := range res.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = formatCell(v)
		}
		if _, err := fmt.Fprintln(tw, strings.Join(cells, "\t")); err != nil {
			return err
		}
	}

	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\n(%d rows, %s)\n", len(res.Rows), res.Duration.Round(1000))
	return err
}

func writeJSON(w io.Writer, res *db.QueryResult) error {
	type jsonPayload struct {
		Columns      []string         `json:"columns,omitempty"`
		Rows         []map[string]any `json:"rows,omitempty"`
		RowsAffected int64            `json:"rows_affected"`
		CommandTag   string           `json:"command_tag"`
		DurationMs   float64          `json:"duration_ms"`
	}

	payload := jsonPayload{
		Columns:      res.Columns,
		RowsAffected: res.RowsAffected,
		CommandTag:   res.CommandTag,
		DurationMs:   float64(res.Duration.Microseconds()) / 1000.0,
	}

	if res.HasRows {
		payload.Rows = make([]map[string]any, 0, len(res.Rows))
		for _, row := range res.Rows {
			obj := make(map[string]any, len(res.Columns))
			for i, col := range res.Columns {
				if i < len(row) {
					obj[col] = row[i]
				}
			}
			payload.Rows = append(payload.Rows, obj)
		}
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}

func writeCSV(w io.Writer, res *db.QueryResult) error {
	if !res.HasRows {
		_, err := fmt.Fprintf(w, "%s,%d\n", res.CommandTag, res.RowsAffected)
		return err
	}

	cw := csv.NewWriter(w)
	if err := cw.Write(res.Columns); err != nil {
		return err
	}
	for _, row := range res.Rows {
		record := make([]string, len(row))
		for i, v := range row {
			record[i] = formatCell(v)
		}
		if err := cw.Write(record); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func formatCell(v any) string {
	if v == nil {
		return "NULL"
	}
	return fmt.Sprintf("%v", v)
}
