package csvfilter

import "io"

// FilterCSV streams CSV records from r to w, keeping the header and rows where keep(col) is true.
func FilterCSV(r io.Reader, w io.Writer, colName string, keep func(string) bool) error {
	return nil
}
