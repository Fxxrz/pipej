package main

import (
	"fmt"
	"io"
	"os"
)

// Big Money-ne ASCII art, split by glyph so the hook of j stays cyan.
var logo = [...]struct{ pipe, j string }{
	{`           /$$`, ``},
	{`          |__/`, ``},
	{`  /$$$$$$  /$$  /$$$$$$   /$$$$$$  `, `/$$`},
	{` /$$__  $$| $$ /$$__  $$ /$$__  $$`, `|__/`},
	{`| $$  \ $$| $$| $$  \ $$| $$$$$$$$ `, `/$$`},
	{`| $$  | $$| $$| $$  | $$| $$_____/`, `| $$`},
	{`| $$$$$$$/| $$| $$$$$$$/|  $$$$$$$`, `| $$`},
	{`| $$____/ |__/| $$____/  \_______/`, `| $$`},
	{`| $$          | $$           `, `/$$  | $$`},
	{`| $$          | $$          `, `|  $$$$$$/`},
	{`|__/          |__/           `, `\______/`},
}

const (
	solarBlue  = "\x1b[38;2;36;114;200m"
	solarCyan  = "\x1b[38;2;17;168;205m"
	resetColor = "\x1b[0m"
)

func printLogo(out io.Writer) {
	color := false
	if file, ok := out.(*os.File); ok && os.Getenv("NO_COLOR") == "" {
		term := os.Getenv("TERM")
		info, err := file.Stat()
		color = term != "" && term != "dumb" && err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	writeLogo(out, color, "\n")
}

func writeLogo(out io.Writer, color bool, lineEnd string) {
	for _, line := range logo {
		if color {
			fmt.Fprint(out, solarBlue, line.pipe, solarCyan, line.j, resetColor, lineEnd)
		} else {
			fmt.Fprint(out, line.pipe, line.j, lineEnd)
		}
	}
}
