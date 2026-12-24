package cli

import (
	"fmt"
	"strconv"
	"strings"
)

// printable keeps names written by others from controlling the terminal.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if !strconv.IsPrint(r) {
			return -1
		}
		return r
	}, text)
}

func formatInterval(seconds int) string {
	if seconds%60 != 0 {
		return fmt.Sprintf("%ds", seconds)
	}
	return fmt.Sprintf("%dm", seconds/60)
}
