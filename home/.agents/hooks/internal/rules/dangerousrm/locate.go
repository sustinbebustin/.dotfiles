package dangerousrm

import (
	"mvdan.cc/sh/v3/syntax"

	"agent-hooks/internal/hook"
)

// Locator says where the calls of one command run and what their words hold,
// read with the resolver this package places rm targets with. It is the one
// part of that resolver lent out: dangerousgit asks it which directory a git
// or gh call runs in, to read the remotes of the repository there, which is
// the question this package already answers for rm and must not get a second,
// weaker answer.
type Locator struct{ s *scope }

// Locate reads file, the parsed command of req.
func Locate(req *hook.Request, file *syntax.File) Locator {
	return Locator{scan(req, file, assumeNothing)}
}

// Dirs returns every directory c may run in, cleaned: where the shell is at
// that point, or the directory a wrapper such as `env -C` moves the one call
// to. ok is false when that is unknown, and when getting there took a `..`,
// which a symlink can send somewhere the cleaned text does not say.
func (l Locator) Dirs(c *syntax.CallExpr) (dirs []string, ok bool) {
	wd := l.s.rmDirs(c)
	if len(wd.dirs) == 0 || wd.climbed {
		return nil, false
	}
	return wd.dirs, true
}

// Values returns every text the argument w of c may be, each one whole
// argument. ok is false when it cannot be reduced to literals or may split.
// Brace and glob characters come through as text; a caller that cares rejects
// them.
func (l Locator) Values(w *syntax.Word, c *syntax.CallExpr) (values []string, ok bool) {
	return l.s.resolveWord(w, off(c.Pos()), true)
}

// Redefines reports whether the command may define a function or alias under
// name, so that a call by that name need not run the program.
func (l Locator) Redefines(name string) bool {
	return l.s.shadows.has(name)
}
