package callerlist

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"regexp"
	"strings"
)

var callerNumberPattern = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)

// NormalizeNumber trims and validates a caller number.
func NormalizeNumber(raw string) (string, error) {
	number := strings.TrimSpace(raw)
	if !callerNumberPattern.MatchString(number) {
		return "", fmt.Errorf("%w: number %q must match %s", ErrCallerListInvalid, raw, callerNumberPattern.String())
	}
	return number, nil
}

// NormalizeEntry trims and validates one caller entry.
func NormalizeEntry(entry CallerEntry) (CallerEntry, error) {
	number, err := NormalizeNumber(entry.Number)
	if err != nil {
		return CallerEntry{}, err
	}
	note := strings.TrimSpace(entry.Note)
	if len(note) > 255 {
		return CallerEntry{}, fmt.Errorf("%w: note must be at most 255 bytes", ErrCallerListInvalid)
	}
	return CallerEntry{Number: number, Note: note}, nil
}

// NormalizeEntries validates entries and keeps the last row for duplicate
// numbers, preserving first-seen order.
func NormalizeEntries(entries []CallerEntry) ([]CallerEntry, error) {
	result := make([]CallerEntry, 0, len(entries))
	index := make(map[string]int, len(entries))
	for _, entry := range entries {
		normalized, err := NormalizeEntry(entry)
		if err != nil {
			return nil, err
		}
		if at, exists := index[normalized.Number]; exists {
			result[at] = normalized
			continue
		}
		index[normalized.Number] = len(result)
		result = append(result, normalized)
	}
	return result, nil
}

// ParseEntriesCSV parses a UTF-8 CSV with optional header number,note. Blank
// lines are skipped and duplicate numbers keep the last row.
func ParseEntriesCSV(text string) ([]CallerEntry, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	reader := csv.NewReader(strings.NewReader(text))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%w: invalid CSV: %v", ErrCallerListInvalid, err)
	}
	if len(rows) == 0 {
		return []CallerEntry{}, nil
	}
	start := 0
	first := rows[0]
	if len(first) > 0 && strings.EqualFold(strings.TrimSpace(first[0]), "number") {
		start = 1
	}
	entries := make([]CallerEntry, 0, len(rows)-start)
	for i := start; i < len(rows); i++ {
		row := rows[i]
		if len(row) == 0 || strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		if len(row) > 2 {
			return nil, fmt.Errorf("%w: line %d has more than 2 columns", ErrCallerListInvalid, i+1)
		}
		entry := CallerEntry{Number: row[0]}
		if len(row) == 2 {
			entry.Note = row[1]
		}
		normalized, err := NormalizeEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		entries = append(entries, normalized)
	}
	if len(entries) > MaxCallerEntries {
		return nil, fmt.Errorf("%w: at most %d entries per list", ErrCallerListInvalid, MaxCallerEntries)
	}
	return entries, nil
}

// EntriesCSV renders entries as number,note CSV.
func EntriesCSV(entries []CallerEntry) string {
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	_ = writer.Write([]string{"number", "note"})
	for _, entry := range entries {
		_ = writer.Write([]string{entry.Number, entry.Note})
	}
	writer.Flush()
	return buf.String()
}
