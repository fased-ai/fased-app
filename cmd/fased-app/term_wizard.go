package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

const (
	wizReset  = "\033[0m"
	wizBold   = "\033[1m"
	wizDim    = "\033[2m"
	wizCoral  = "\033[38;2;229;71;106m"
	wizSlate  = "\033[90m"
	wizGreen  = "\033[32m"
	wizAmber  = "\033[33m"
	wizWhite  = "\033[97m"
	wizBoxLen = 62
)

var tailscaleLoginURLRe = regexp.MustCompile(`https://login\.tailscale\.com/[^\s"'<>]+`)

func extractTailscaleAuthURL(line string) string {
	return strings.TrimRight(tailscaleLoginURLRe.FindString(line), ".,);]")
}

type wizardSection struct {
	Heading string
	Lines   []string
}

type termWizard struct {
	out   io.Writer
	color bool
}

func newTermWizard(out io.Writer) *termWizard {
	return &termWizard{
		out:   out,
		color: wizardSupportsColor(out),
	}
}

func wizardSupportsColor(out io.Writer) bool {
	if out == nil {
		return false
	}
	if strings.TrimSpace(os.Getenv("NO_COLOR")) != "" || strings.TrimSpace(os.Getenv("CI")) != "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb") {
		return false
	}
	f, ok := out.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

func (w *termWizard) paint(code, text string) string {
	if !w.color || code == "" {
		return text
	}
	return code + text + wizReset
}

func (w *termWizard) Banner(mode, subtitle, version string) {
	if w.out == nil {
		return
	}
	ver := strings.TrimSpace(version)
	if ver != "" && !strings.HasPrefix(ver, "v") {
		ver = "v" + ver
	}
	art := []struct {
		glyph string
		right string
	}{
		{`███████╗ █████╗ ███████╗███████╗██████╗`, strings.TrimSpace(mode)},
		{`██╔════╝██╔══██╗██╔════╝██╔════╝██╔══██╗`, ver},
		{`█████╗  ███████║███████╗█████╗  ██║  ██║`, ""},
		{`██╔══╝  ██╔══██║╚════██║██╔══╝  ██║  ██║`, ""},
		{`██║     ██║  ██║███████║███████╗██████╔╝`, strings.TrimSpace(subtitle)},
		{`╚═╝     ╚═╝  ╚═╝╚══════╝╚══════╝╚═════╝`, ""},
	}
	boxLen := wizBoxLen
	for _, row := range art {
		rightLen := utf8.RuneCountInString(row.right)
		needed := 4 + utf8.RuneCountInString(row.glyph)
		if rightLen > 0 {
			needed += 2 + rightLen
		}
		if needed > boxLen {
			boxLen = needed
		}
	}
	fmt.Fprintln(w.out)
	fmt.Fprintln(w.out, w.paint(wizSlate, "╭"+strings.Repeat("─", boxLen)+"╮"))
	for _, row := range art {
		pad := boxLen - 4 - utf8.RuneCountInString(row.glyph) - utf8.RuneCountInString(row.right)
		if pad < 2 {
			pad = 2
		}
		leftPart := w.paint(wizCoral+wizBold, row.glyph)
		rightPart := row.right
		if rightPart != "" {
			if row.right == ver {
				rightPart = w.paint(wizDim, rightPart)
			} else {
				rightPart = w.paint(wizWhite+wizBold, rightPart)
			}
		}
		fmt.Fprintf(w.out, "%s  %s%s%s  %s\n",
			w.paint(wizSlate, "│"),
			leftPart,
			strings.Repeat(" ", pad),
			rightPart,
			w.paint(wizSlate, "│"),
		)
	}
	fmt.Fprintln(w.out, w.paint(wizSlate, "╰"+strings.Repeat("─", boxLen)+"╯"))
	fmt.Fprintln(w.out)
}

func (w *termWizard) StepStart(step, total int, msg string) {
	if w.out == nil {
		return
	}
	tag := w.paint(wizDim, fmt.Sprintf("[%d/%d]", step, total))
	arrow := w.paint(wizCoral+wizBold, "▶")
	fmt.Fprintf(w.out, "  %s %s %s\n", tag, arrow, msg)
}

func (w *termWizard) StepOK(step, total int, msg string) {
	if w.out == nil {
		return
	}
	tag := w.paint(wizDim, fmt.Sprintf("[%d/%d]", step, total))
	check := w.paint(wizGreen+wizBold, "✓")
	fmt.Fprintf(w.out, "  %s %s %s\n", tag, check, msg)
}

func (w *termWizard) StepWarn(step, total int, msg string) {
	if w.out == nil {
		return
	}
	tag := w.paint(wizDim, fmt.Sprintf("[%d/%d]", step, total))
	mark := w.paint(wizAmber+wizBold, "!")
	fmt.Fprintf(w.out, "  %s %s %s\n", tag, mark, msg)
}

func (w *termWizard) ActionBox(title string, lines []string) {
	w.framedLines(wizCoral, title, lines)
}

func (w *termWizard) SummaryCard(title string, sections []wizardSection) {
	if w.out == nil {
		return
	}
	fmt.Fprintln(w.out)
	header := fmt.Sprintf("─ %s ", strings.TrimSpace(title))
	fill := wizBoxLen - utf8.RuneCountInString(header)
	if fill < 2 {
		fill = 2
	}
	fmt.Fprintf(w.out, "%s%s%s\n",
		w.paint(wizCoral, "╭"),
		w.paint(wizCoral+wizBold, header)+w.paint(wizCoral, strings.Repeat("─", fill)),
		w.paint(wizCoral, "╮"),
	)
	for i, sec := range sections {
		if i > 0 {
			fmt.Fprintln(w.out)
		}
		if sec.Heading != "" {
			fmt.Fprintf(w.out, "  %s\n", w.paint(wizWhite+wizBold, sec.Heading))
		}
		for _, line := range sec.Lines {
			fmt.Fprintf(w.out, "  %s\n", line)
		}
	}
	fmt.Fprintln(w.out, w.paint(wizCoral, "╰"+strings.Repeat("─", wizBoxLen)+"╯"))
	fmt.Fprintln(w.out)
}

func (w *termWizard) framedLines(borderColor, title string, lines []string) {
	if w.out == nil {
		return
	}
	fmt.Fprintln(w.out)
	header := fmt.Sprintf("─ %s ", strings.TrimSpace(title))
	fill := wizBoxLen - utf8.RuneCountInString(header)
	if fill < 2 {
		fill = 2
	}
	fmt.Fprintf(w.out, "  %s%s%s\n",
		w.paint(borderColor, "╭"),
		w.paint(borderColor+wizBold, header)+w.paint(borderColor, strings.Repeat("─", fill)),
		w.paint(borderColor, "╮"),
	)
	for _, line := range lines {
		if strings.HasPrefix(line, "https://") {
			line = w.paint(wizBold+wizWhite, line)
		}
		fmt.Fprintf(w.out, "  %s  %s\n", w.paint(borderColor, "│"), line)
	}
	fmt.Fprintf(w.out, "  %s\n", w.paint(borderColor, "╰"+strings.Repeat("─", wizBoxLen)+"╯"))
	fmt.Fprintln(w.out)
}
