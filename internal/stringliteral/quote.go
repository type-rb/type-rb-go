package stringliteral

import "strings"

// Quote writes a double-quoted TypeRB literal, including interpolation guards.
func Quote(value string) string {
	const hex = "0123456789abcdef"
	var out strings.Builder
	out.Grow(len(value) + 2)
	out.WriteByte('"')
	for i, r := range value {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\n':
			out.WriteString("\\n")
		case '\r':
			out.WriteString("\\r")
		case '\t':
			out.WriteString("\\t")
		case '#':
			if i+1 < len(value) && value[i+1] == '{' {
				out.WriteByte('\\')
			}
			out.WriteByte('#')
		default:
			if r < 0x20 || (r >= 0x7f && r <= 0xa0) || r == 0x200b || r == 0xfeff || r == 0x2028 || r == 0x2029 {
				out.WriteString("\\u")
				for shift := 12; shift >= 0; shift -= 4 {
					out.WriteByte(hex[(r>>shift)&15])
				}
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}
