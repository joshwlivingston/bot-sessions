package approval

import (
	"errors"
	"slices"
	"strings"
)

// shellCommand is one simple command found in a Bash or PowerShell command
// line, including commands inside substitutions and script blocks.
type shellCommand struct {
	words []string
	// expands holds, for each word, whether the shell may replace or split
	// part of it: a variable, a substitution, a glob or a brace expansion.
	expands []bool
	// quotes holds, for each PowerShell word, whether its value holds a ".
	// Some PowerShell editions pass such an argument to a program unescaped,
	// so the program may split it there.
	quotes []bool
	// splitsQuotes reports whether the PowerShell that runs the command
	// splits an argument at a ". It is nil for a POSIX shell.
	splitsQuotes func() bool
	// text is the command's source.
	text string
	// stdin is the text a here-document, here-string or piped literal feeds
	// the command. hasStdin tells an empty stdin from a missing one.
	stdin    string
	hasStdin bool
	// stdinExpands is set when stdin is an unquoted here-document, whose
	// variables the parser leaves unexpanded.
	stdinExpands bool
	// stdinLiteral is set when stdin is a quoted here-document, which the
	// shell leaves as it is.
	stdinLiteral bool
	// piped is set when a pipe feeds the command, from the command at
	// index pipeFrom.
	piped    bool
	pipeFrom int
	// stdinFile is the file that a < redirect reads.
	stdinFile string
	// literal is set when the command is a single quoted string, which
	// PowerShell writes to its output.
	literal bool
	// singleQuoted is set when that string is single-quoted, so PowerShell
	// expands nothing in it.
	singleQuoted bool
	// scope is the subshell, substitution or script block that holds the
	// command. A cd inside it leaves the outer scopes as they are.
	scope int
	// redirects are the files that > and >> write.
	redirects []redirect
}

// changes reports whether the shell may change word i before the program
// reads it: by expanding it, or by splitting it at a ".
func (c shellCommand) changes(i int) bool {
	return c.expands[i] || c.quotes[i] && c.splits()
}

// expandsFrom reports whether the shell expands a word from index first on.
func (c shellCommand) expandsFrom(first int) bool {
	return slices.Contains(c.expands[first:], true)
}

// splitsFrom reports whether PowerShell splits a word from index first on.
func (c shellCommand) splitsFrom(first int) bool {
	return slices.Contains(c.quotes[first:], true) && c.splits()
}

// changesFrom reports whether the shell may change a word from index first
// on.
func (c shellCommand) changesFrom(first int) bool {
	return c.expandsFrom(first) || c.splitsFrom(first)
}

func (c shellCommand) splits() bool {
	return c.splitsQuotes != nil && c.splitsQuotes()
}

type redirect struct {
	target string
	append bool
}

// shellLine is a parsed command line.
type shellLine struct {
	cmds []shellCommand
	// parents maps each scope to the scope that holds it. Scope 0 is the
	// line itself, and its parent is -1.
	parents []int
	// unparsed holds text that the shell expands but the parser doesn't
	// read: unquoted here-documents and expandable here-strings.
	unparsed []string
}

var errUnterminated = errors.New("unterminated quote, substitution or here-document")

// splitCommands returns every simple command in a Bash or PowerShell command
// line, in source order. It reads quoting, escapes, substitutions and
// here-documents well enough to find each command's words. It leaves
// variables unexpanded.
func splitCommands(line string, powershell bool) (shellLine, error) {
	p := &shellParser{src: []rune(line), ps: powershell, parents: []int{-1}}
	if _, err := p.parseList(0); err != nil {
		return shellLine{}, err
	}
	// A here-document's text arrives after the commands on its line, so
	// piped text is filled in once the whole line is read.
	for i := range p.cmds {
		if c := &p.cmds[i]; c.piped && !c.hasStdin {
			c.stdin, c.hasStdin, c.stdinLiteral, c.stdinExpands = pipedText(p.cmds[c.pipeFrom], p.ps)
		}
	}
	return shellLine{cmds: p.cmds, parents: p.parents, unparsed: p.unparsed}, nil
}

type heredoc struct {
	cmd       int
	delim     string
	stripTabs bool
	quoted    bool
}

type shellParser struct {
	src      []rune
	pos      int
	ps       bool
	cmds     []shellCommand
	pending  []heredoc
	scope    int
	parents  []int
	unparsed []string
	// expanded is set while parseWord reads text that the shell may expand.
	expanded bool
	// brace is set while parseWord reads a word with an unquoted {.
	brace bool
	// single is set when the word that parseWord last read is one
	// single-quoted string and nothing else. PowerShell expands nothing in
	// it, even a " or $ inside the quotes.
	single bool
}

// nested parses a list until closer in a new scope.
func (p *shellParser) nested(closer rune) ([]int, error) {
	outer := p.scope
	p.scope = len(p.parents)
	p.parents = append(p.parents, outer)
	defer func() { p.scope = outer }()
	return p.parseList(closer)
}

func (p *shellParser) peek(off int) rune {
	if p.pos+off < len(p.src) {
		return p.src[p.pos+off]
	}
	return 0
}

func (p *shellParser) skipBlanks() {
	for {
		switch r := p.peek(0); {
		case r == ' ' || r == '\t' || r == '\r':
			p.pos++
		case (r == '\\' && !p.ps || r == '`' && p.ps) && p.peek(1) == '\n':
			p.pos += 2
		case p.ps && r == '<' && p.peek(1) == '#':
			end := strings.Index(string(p.src[p.pos:]), "#>")
			if end < 0 {
				p.pos = len(p.src)
				return
			}
			p.pos += len([]rune(string(p.src[p.pos:])[:end])) + 2
		case r == '#':
			for p.peek(0) != '\n' && p.peek(0) != 0 {
				p.pos++
			}
		default:
			return
		}
	}
}

// parseList reads commands until stop, or until the input ends when stop is
// 0, and returns the indexes of its own level's commands.
func (p *shellParser) parseList(stop rune) ([]int, error) {
	var top []int
	pipeFrom := -1
	for {
		p.skipBlanks()
		switch r := p.peek(0); {
		case r == 0:
			if stop != 0 {
				return top, errUnterminated
			}
			return top, nil
		case r == stop:
			p.pos++
			return top, nil
		case r == '\n':
			p.pos++
			if err := p.readHeredocs(); err != nil {
				return top, err
			}
			pipeFrom = -1
			continue
		case r == ';' || r == '|' || r == '&':
			// An empty command, such as a leading separator.
			p.pos++
			continue
		case r == '(' || p.ps && r == '{':
			p.pos++
			closer := ')'
			if r == '{' {
				closer = '}'
			}
			if _, err := p.nested(closer); err != nil {
				return top, err
			}
			pipeFrom = -1
			p.skipSeparator()
			continue
		}
		idx, err := p.parseCommand(stop)
		if err != nil {
			return top, err
		}
		top = append(top, idx)
		if pipeFrom >= 0 {
			p.cmds[idx].piped = true
			p.cmds[idx].pipeFrom = pipeFrom
		}
		pipeFrom = -1
		if p.skipSeparator() == "|" {
			pipeFrom = idx
		}
	}
}

// skipSeparator consumes the operator after a command and returns it.
func (p *shellParser) skipSeparator() string {
	p.skipBlanks()
	r, next := p.peek(0), p.peek(1)
	switch {
	case r == '&' && next == '&', r == '|' && next == '|':
		p.pos += 2
		return string([]rune{r, next})
	case r == ';', r == '|', r == '&':
		p.pos++
		return string(r)
	}
	return ""
}

// pipedText is what a command writes to the next command in a pipeline,
// when the parser can tell. literal is set when the shell leaves the text
// as it is: a single-quoted PowerShell string, or a quoted here-document.
// expands is set for an unquoted here-document.
func pipedText(from shellCommand, powershell bool) (text string, ok, literal, expands bool) {
	switch {
	case powershell && from.literal:
		return from.words[0] + "\n", true, from.singleQuoted, false
	case len(from.words) == 1 && from.words[0] == "cat" && from.hasStdin:
		return from.stdin, true, from.stdinLiteral, from.stdinExpands
	case !powershell && len(from.words) > 1 && from.words[0] == "echo" && !strings.HasPrefix(from.words[1], "-"):
		return strings.Join(from.words[1:], " ") + "\n", true, false, false
	}
	return "", false, false, false
}

func (p *shellParser) endsCommand(r, stop rune) bool {
	switch r {
	case 0, '\n', ';', '|':
		return true
	case '&':
		// In PowerShell a lone & is the call operator.
		return !p.ps || p.peek(1) == '&'
	}
	return stop != 0 && r == stop
}

func (p *shellParser) parseCommand(stop rune) (int, error) {
	idx := len(p.cmds)
	p.cmds = append(p.cmds, shellCommand{scope: p.scope})
	start := p.pos
	var words []string
	var expands, quotes []bool
	literal, singleQuoted := false, false
	for {
		p.skipBlanks()
		r := p.peek(0)
		if p.endsCommand(r, stop) {
			break
		}
		if r == '>' || r == '<' || r == '&' && p.peek(1) == '>' {
			if err := p.parseRedirect(idx); err != nil {
				return idx, err
			}
			continue
		}
		wordStart := p.pos
		p.expanded, p.brace = false, false
		w, err := p.parseWord(stop)
		if err != nil {
			return idx, err
		}
		if p.brace && (strings.Contains(w, ",") || strings.Contains(w, "..")) {
			p.expanded = true
		}
		if p.pos == wordStart {
			// A character that every rule leaves unconsumed, such as a stray ).
			p.pos++
			continue
		}
		// The 2 in 2>&1 names a stream.
		if (p.peek(0) == '>' || p.peek(0) == '<') && strings.Trim(w, "0123456789*") == "" {
			continue
		}
		first := string(p.src[wordStart:min(wordStart+2, len(p.src))])
		literal = len(words) == 0 && (first[0] == '\'' || first[0] == '"' || first == "@'" || first == `@"`)
		singleQuoted = literal && p.single
		words = append(words, w)
		expands = append(expands, p.expanded)
		quotes = append(quotes, p.ps && strings.Contains(w, `"`))
	}
	c := &p.cmds[idx]
	c.words = words
	c.expands = expands
	c.quotes = quotes
	c.text = strings.TrimSpace(string(p.src[start:p.pos]))
	c.literal = p.ps && literal && len(words) == 1
	c.singleQuoted = c.literal && singleQuoted
	return idx, nil
}

func (p *shellParser) parseRedirect(idx int) error {
	if !p.ps && p.peek(0) == '<' && p.peek(1) == '<' {
		if p.peek(2) == '<' {
			p.pos += 3
			p.skipBlanks()
			w, err := p.parseWord(0)
			p.cmds[idx].stdin, p.cmds[idx].hasStdin = w+"\n", true
			return err
		}
		p.pos += 2
		h := heredoc{cmd: idx}
		if p.peek(0) == '-' {
			h.stripTabs = true
			p.pos++
		}
		p.skipBlanks()
		start := p.pos
		delim, err := p.parseWord(0)
		if err != nil {
			return err
		}
		h.delim = delim
		h.quoted = strings.ContainsAny(string(p.src[start:p.pos]), `'"\`)
		p.pending = append(p.pending, h)
		return nil
	}
	start := p.pos
	for strings.ContainsRune("<>&|", p.peek(0)) && p.peek(0) != 0 {
		p.pos++
	}
	op := string(p.src[start:p.pos])
	p.skipBlanks()
	if p.endsCommand(p.peek(0), 0) {
		return nil
	}
	target, err := p.parseWord(0)
	if err == nil && op == "<" && !p.ps {
		p.cmds[idx].stdinFile = target
	}
	// >&2 names a stream instead of a file.
	if err == nil && strings.Contains(op, ">") && !strings.HasSuffix(op, "&") {
		p.cmds[idx].redirects = append(p.cmds[idx].redirects, redirect{target: target, append: strings.Contains(op, ">>")})
	}
	return err
}

// readHeredocs reads the body of each here-document opened on the line
// that just ended.
func (p *shellParser) readHeredocs() error {
	for _, h := range p.pending {
		var body strings.Builder
		for {
			if p.pos >= len(p.src) {
				return errUnterminated
			}
			end := p.pos
			for end < len(p.src) && p.src[end] != '\n' {
				end++
			}
			line := string(p.src[p.pos:end])
			p.pos = min(end+1, len(p.src))
			line = strings.TrimSuffix(line, "\r")
			if h.stripTabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == h.delim {
				break
			}
			body.WriteString(line + "\n")
		}
		p.cmds[h.cmd].stdin, p.cmds[h.cmd].hasStdin = body.String(), true
		p.cmds[h.cmd].stdinLiteral = h.quoted
		if !h.quoted {
			p.cmds[h.cmd].stdinExpands = true
			p.unparsed = append(p.unparsed, body.String())
		}
	}
	p.pending = nil
	return nil
}

func (p *shellParser) parseWord(stop rune) (string, error) {
	var b strings.Builder
	start := p.pos
	parts, single := 0, true
	// A nested parse sets p.single for its own words, so it is set on return.
	done := func() (string, error) {
		p.single = parts == 1 && single
		return b.String(), nil
	}
	for {
		r := p.peek(0)
		switch {
		case r == ' ' || r == '\t' || r == '\r' || r == '>' || r == '<' || r == '(' || r == ')' || p.endsCommand(r, stop):
			return done()
		case p.ps && r == '}' && stop == '}':
			return done()
		}
		parts++
		if r != '\'' && (!p.ps || r != '@' || p.pos != start || p.peek(1) != '\'') {
			single = false
		}
		switch {
		case r == '\'':
			s, err := p.singleQuoted()
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case r == '"':
			s, err := p.doubleQuoted()
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case p.ps && r == '@' && p.pos == start && (p.peek(1) == '\'' || p.peek(1) == '"'):
			expandable := p.peek(1) == '"'
			s, err := p.hereString()
			if err != nil {
				return "", err
			}
			if expandable {
				p.unparsed = append(p.unparsed, s)
				p.expanded = true
			}
			b.WriteString(s)
		case p.ps && r == '{' && p.pos == start:
			s, err := p.substitution('}', 1)
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case (r == '$' || p.ps && r == '@') && p.peek(1) == '(':
			s, err := p.substitution(')', 2)
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case !p.ps && r == '`':
			p.expanded = true
			s, err := p.backtick()
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case !p.ps && r == '\\' || p.ps && r == '`':
			p.pos++
			if next := p.peek(0); next != 0 && next != '\n' {
				if p.ps {
					next = psEscape(next)
				}
				b.WriteRune(next)
			}
			if p.peek(0) != 0 {
				p.pos++
			}
		default:
			// Bash expands variables and globs in an unquoted word, and braces
			// that hold a comma or "..". PowerShell expands variables and
			// splats arrays.
			if r == '$' || p.ps && r == '@' || !p.ps && strings.ContainsRune("*?[", r) {
				p.expanded = true
			}
			if !p.ps && r == '{' {
				p.brace = true
			}
			b.WriteRune(r)
			p.pos++
		}
	}
}

func (p *shellParser) singleQuoted() (string, error) {
	p.pos++
	var b strings.Builder
	for {
		r := p.peek(0)
		switch {
		case r == 0:
			return "", errUnterminated
		case r == '\'' && p.ps && p.peek(1) == '\'':
			b.WriteRune('\'')
			p.pos += 2
		case r == '\'':
			p.pos++
			return b.String(), nil
		default:
			b.WriteRune(r)
			p.pos++
		}
	}
}

func (p *shellParser) doubleQuoted() (string, error) {
	p.pos++
	var b strings.Builder
	for {
		r := p.peek(0)
		switch {
		case r == 0:
			return "", errUnterminated
		case r == '"' && p.ps && p.peek(1) == '"':
			b.WriteRune('"')
			p.pos += 2
		case r == '"':
			p.pos++
			return b.String(), nil
		case (r == '$' || p.ps && r == '@') && p.peek(1) == '(':
			s, err := p.substitution(')', 2)
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case !p.ps && r == '`':
			p.expanded = true
			s, err := p.backtick()
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case !p.ps && r == '\\' && strings.ContainsRune("\"\\$`\n", p.peek(1)):
			if p.peek(1) != '\n' {
				b.WriteRune(p.peek(1))
			}
			p.pos += 2
		case p.ps && r == '`' && p.peek(1) != 0:
			b.WriteRune(psEscape(p.peek(1)))
			p.pos += 2
		default:
			if r == '$' {
				p.expanded = true
			}
			b.WriteRune(r)
			p.pos++
		}
	}
}

// hereString reads a PowerShell here-string, whose closing '@ or "@ starts
// a line.
func (p *shellParser) hereString() (string, error) {
	quote := p.peek(1)
	p.pos += 2
	for p.peek(0) == ' ' || p.peek(0) == '\t' || p.peek(0) == '\r' {
		p.pos++
	}
	if p.peek(0) != '\n' {
		return "", errUnterminated
	}
	p.pos++
	rest := string(p.src[p.pos:])
	closer := "\n" + string(quote) + "@"
	var body string
	if strings.HasPrefix(rest, string(quote)+"@") {
		body, rest = "", rest[2:]
	} else {
		i := strings.Index(rest, closer)
		if i < 0 {
			return "", errUnterminated
		}
		body, rest = rest[:i], rest[i+len(closer):]
	}
	p.pos = len(p.src) - len([]rune(rest))
	return strings.TrimSuffix(body, "\r"), nil
}

// substitution parses $( ), @( ) or { } as a nested command list. Its value
// is the here-document text when the list is a lone cat that reads one, as
// in "$(cat <<'EOF' ... EOF)", and the source text otherwise.
func (p *shellParser) substitution(closer rune, openLen int) (string, error) {
	start := p.pos
	p.pos += openLen
	// The nested commands' words reset expanded and brace.
	expanded, brace := p.expanded, p.brace
	top, err := p.nested(closer)
	p.expanded, p.brace = expanded, brace
	if err != nil {
		return "", err
	}
	if len(top) == 1 {
		c := p.cmds[top[0]]
		if len(c.words) == 1 && c.words[0] == "cat" && c.hasStdin {
			// Only a quoted here-document reaches the word as it is.
			p.expanded = p.expanded || !c.stdinLiteral
			return strings.TrimRight(c.stdin, "\n"), nil
		}
	}
	p.expanded = true
	return string(p.src[start:p.pos]), nil
}

// backtick parses a Bash `...` substitution.
func (p *shellParser) backtick() (string, error) {
	start := p.pos
	p.pos++
	var inner strings.Builder
	for {
		r := p.peek(0)
		switch {
		case r == 0:
			return "", errUnterminated
		case r == '\\' && p.peek(1) != 0:
			inner.WriteRune(p.peek(1))
			p.pos += 2
			continue
		case r == '`':
			p.pos++
			// The scope ids continue the outer parser's, so the commands can
			// join its list.
			sub := &shellParser{src: []rune(inner.String()), scope: len(p.parents), parents: append(p.parents, p.scope)}
			if _, err := sub.parseList(0); err != nil {
				return "", err
			}
			p.cmds = append(p.cmds, sub.cmds...)
			p.parents = sub.parents
			p.unparsed = append(p.unparsed, sub.unparsed...)
			return string(p.src[start:p.pos]), nil
		}
		inner.WriteRune(r)
		p.pos++
	}
}

// psEscape returns the character that a PowerShell backtick escape means.
func psEscape(r rune) rune {
	switch r {
	case '0':
		return 0
	case 'a':
		return '\a'
	case 'b':
		return '\b'
	case 'e':
		return 0x1b
	case 'f':
		return '\f'
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case 'v':
		return '\v'
	}
	return r
}
