Implement `FilterCSV(r io.Reader, w io.Writer, colName string, keep func(string) bool) error` in `filter.go`:

1. Read the CSV stream row-by-row using `encoding/csv` (do not read the whole file into memory).
2. If the input is completely empty (`io.EOF` on the first row), return `nil` and write nothing.
3. Find `colName` in the header row. If not found, return a non-nil error.
4. Write the header row to `w`, then write each subsequent row where `keep(row[colIdx])` is `true`.
5. Flush the CSV writer and return any read or write error.
6. Add unit tests covering quoted commas, missing column error, and empty input.
