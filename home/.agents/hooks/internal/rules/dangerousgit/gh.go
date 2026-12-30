package dangerousgit

import (
	"fmt"
	"regexp"
	"strings"

	"agent-hooks/internal/grant"
	"agent-hooks/internal/hook"
	"agent-hooks/internal/shell"
)

// ghCommand returns the two words naming a gh command (`pr merge`), stepping
// over the flags in front of them. It fails when the first is unreadable; verb
// is empty when the second is, or when the command is `gh api`, whose next
// word is an endpoint.
func ghCommand(c *shell.Call) (group, verb string, ok bool) {
	args := c.Args[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		// An unreadable word is as written, quotes included, which still shows
		// a flag: `--repo="$R"`.
		text := a.Text
		if !a.Literal {
			text = strings.TrimLeft(text, `"'`)
		}
		switch {
		case a.Literal && (text == "-R" || text == "--repo"):
			i++
		case strings.HasPrefix(text, "-"):
		case !a.Literal:
			return group, "", group != ""
		case group == "":
			group = text
			if group == "api" {
				return group, "", true
			}
		default:
			return group, text, true
		}
	}
	return group, "", group != ""
}

// asksForHelp reports a call that only prints usage. takesValue says whether
// an option takes the next word, which is then its value and no request for
// help: `gh pr merge 12 --body -h` merges.
func asksForHelp(args []shell.Arg, takesValue func(option string) bool) bool {
	for i, a := range args {
		if !a.Literal || (a.Text != "--help" && a.Text != "-h") {
			continue
		}
		if i == 0 || !strings.HasPrefix(args[i-1].Text, "-") || !takesValue(args[i-1].Text) {
			return true
		}
	}
	return false
}

// ghTakesValue returns whether an option of a gh command may take the next
// word as its value. An option of a command whose flags are not listed may.
func ghTakesValue(command string) func(option string) bool {
	return func(option string) bool {
		if command == "api " {
			kind, _, attached := ghAPIOption(option)
			return kind != 0 && !attached
		}
		return !strings.Contains(option, "=") && !ghFlags[command].takesNoValue(option)
	}
}

// checkGh asks before the gh commands that publish, delete or reconfigure.
// pr merge, release create and workflow run can be waived (see waiver).
func checkGh(c *shell.Call, w *waiver) (hook.Verdict, bool) {
	group, verb, ok := ghCommand(c)
	command := group + " " + verb
	if !ok || asksForHelp(c.Args[1:], ghTakesValue(command)) {
		return hook.Verdict{}, false
	}
	waived := func(op grant.Op) bool {
		return w.waives(op, c, func() ([]string, bool) { return w.ghRepos(c, command) })
	}
	asked := func(format string, args ...any) (hook.Verdict, bool) {
		return hook.Asked(fmt.Sprintf(format, args...)), true
	}
	switch command {
	case "pr merge":
		if waived(grant.PRMerge) {
			return hook.Verdict{}, false
		}
		return asked("gh pr merge merges and may delete the branch - allow?")
	case "pr close":
		return asked("gh pr close closes the pull request, and with --delete-branch deletes its branch - allow?")
	case "issue delete":
		return asked("gh issue delete removes the issue for good - allow?")
	case "release create", "release new":
		if waived(grant.ReleaseCreate) {
			return hook.Verdict{}, false
		}
		return asked("gh release create publishes a release and tag - allow?")
	case "release delete":
		return asked("gh release delete removes a published release and its assets - allow?")
	case "repo delete":
		return hook.Denied("[BLOCKED] gh repo delete removes the repository for good, and is not run from an " +
			"agent. Nothing was deleted. If it is really intended, the user has to run it themselves."), true
	case "repo rename":
		return asked("gh repo rename changes the repository's name and URL - allow?")
	case "repo sync":
		return asked("gh repo sync can update (or with --force reset) a branch - allow?")
	case "repo archive":
		return asked("gh repo archive makes the repository read-only - allow?")
	case "repo edit":
		return asked("gh repo edit changes the repository's settings, which can make it public - allow?")
	case "secret set", "variable set":
		return asked("gh %s set changes a value workflows run with - allow?", group)
	case "secret delete", "secret remove", "variable delete", "variable remove":
		return asked("gh %s %s removes a value workflows run with - allow?", group, verb)
	case "workflow run":
		if waived(grant.WorkflowRun) {
			return hook.Verdict{}, false
		}
		return asked("gh workflow run dispatches a workflow (may trigger a deploy) - allow?")
	case "run cancel", "run rerun", "run delete":
		return asked("gh run %s changes a workflow run - allow?", verb)
	}
	if group == "api" {
		return checkGhAPI(c.Args[1:])
	}
	return hook.Verdict{}, false
}

// ghAPIFlags are the `gh api` options that take a value, by what the value
// says about the request. Short options may be bundled (`-iX DELETE`) and
// carry their value attached (`-fa=b`); long ones attach it with `=`.
var ghAPIFlags = map[string]ghAPIFlag{
	"-X": ghMethod, "--method": ghMethod,
	// A field adds a request body, which makes the request a POST unless a
	// method is given.
	"-f": ghField, "-F": ghField, "--field": ghField, "--raw-field": ghField,
	// The whole body, read from a file or standard input.
	"--input": ghBody,
	"-H":      ghOther, "--header": ghOther, "-q": ghOther, "--jq": ghOther, "-t": ghOther, "--template": ghOther,
	"--hostname": ghOther, "--cache": ghOther, "-p": ghOther, "--preview": ghOther,
}

type ghAPIFlag int

const (
	ghMethod ghAPIFlag = iota + 1
	ghField
	ghBody
	ghOther
)

// ghAPIOption reads one option word of `gh api`: which value option it is, if
// any, and the value attached to it.
func ghAPIOption(text string) (kind ghAPIFlag, value string, attached bool) {
	if strings.HasPrefix(text, "--") {
		flag, value, attached := strings.Cut(text, "=")
		return ghAPIFlags[flag], value, attached
	}
	for j := 1; j < len(text); j++ {
		if kind := ghAPIFlags["-"+text[j:j+1]]; kind != 0 {
			return kind, text[j+1:], j+1 < len(text)
		}
	}
	return 0, "", false
}

// repoEndpoint matches the REST endpoint of a repository itself, as a path or
// as the full URL gh also accepts.
var repoEndpoint = regexp.MustCompile(`^(https://[^/]+/(api/v3/)?|/)?repos/[^/]+/[^/]+/?$`)

// The endpoints of a pull request's or issue's discussion: posting a comment,
// a reply or a review, and editing or deleting one comment.
var (
	discussionPost = regexp.MustCompile(repoPath + `/(pulls|issues)/\d+/(comments(/\d+/replies)?|reviews)$`)
	discussionEdit = regexp.MustCompile(repoPath + `/(pulls|issues)/comments/\d+$`)
	// The pull request or issue itself, whose title and body are prose and
	// whose other fields (state, base) are not.
	discussionItem = regexp.MustCompile(repoPath + `/(pulls|issues)/\d+$`)
)

// repoPath begins a pattern for an endpoint under a repository. A `?` or `#`
// would end the path there, so `repos/o/r?x=/pulls/1` is the repository.
const repoPath = `^/?repos/[^/?#]+/[^/?#]+`

// graphqlMutation matches a GraphQL document's mutation operation: the
// keyword, an optional name, then its variables or selection. The word as
// part of a name (`name:"mutation-lib"`) is not one.
var graphqlMutation = regexp.MustCompile(`(^|[^\w-])mutation(\s+\w+)?\s*[({]`)

// isDiscussion reports an API write that only adds to or edits a discussion,
// which `gh pr comment`, `gh pr review` and `gh pr edit` do without a prompt.
// prose says the request is shown to set nothing but a title or a body.
func isDiscussion(method, endpoint string, prose bool) bool {
	switch method {
	case "POST":
		return discussionPost.MatchString(endpoint)
	case "PATCH":
		return discussionEdit.MatchString(endpoint) || (prose && discussionItem.MatchString(endpoint))
	case "DELETE":
		return discussionEdit.MatchString(endpoint)
	}
	return false
}

// setsProse reports a field (`title=x`, `body=@file`) that sets a title or a
// body and, where it cannot be read, is still one word.
func setsProse(field shell.Arg) bool {
	name, _, assigns := strings.Cut(strings.TrimLeft(field.Text, `"'`), "=")
	return assigns && (name == "title" || name == "body") && (field.Literal || field.Whole)
}

// checkGhAPI asks for a `gh api` call that writes: a method other than GET,
// given or implied by a field. Deleting a repository is denied, as `gh repo
// delete` is. The method decides, so an endpoint or a field value the reader
// cannot work out changes nothing; a method it cannot work out is left alone.
// A write to a discussion (isDiscussion) is left alone when its endpoint can
// be read. A GraphQL call asks when a query written in the command holds a
// mutation, or when the query or the whole body comes from a file.
func checkGhAPI(args []shell.Arg) (hook.Verdict, bool) {
	var (
		method   string
		endpoint shell.Arg
		named    bool
	)
	fields, mutation := false, false
	// other is set by anything that may put more than a title or body in the
	// request: another field, a body file, a word that may hold either.
	other := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		// An unreadable word is as written, quotes included, which still shows
		// the flag it starts with: `--field=title="$T"`.
		text := a.Text
		if !a.Literal {
			text = strings.TrimLeft(text, `"'`)
		}
		if !strings.HasPrefix(text, "-") {
			other = other || !a.Literal
			if !named && (!a.Literal || text != "api") {
				endpoint, named = a, true
			}
			continue
		}
		kind, text, attached := ghAPIOption(text)
		if kind == 0 {
			other = other || !a.Literal
			continue
		}
		value := shell.Arg{Text: text, Literal: a.Literal, Whole: a.Whole}
		if !attached {
			i++
			if i >= len(args) {
				break
			}
			value = args[i]
		}
		other = other || (!value.Literal && !value.Whole)
		switch kind {
		case ghMethod:
			if !value.Literal {
				return hook.Verdict{}, false
			}
			method = value.Text
		case ghField:
			fields = true
			other = other || !setsProse(value)
			// The value is read as written: `query="mutation { x(id: $ID) }"`
			// shows its mutation, and `query=@file` hides what it sends.
			mutation = mutation || graphqlMutation.MatchString(value.Text) || strings.Contains(value.Text, "query=@")
		case ghBody:
			// A body the command does not show may hold a mutation.
			fields, mutation, other = true, true, true
		case ghOther:
		}
	}
	method = strings.ToUpper(method)
	if method == "" {
		method = "GET"
		if fields {
			method = "POST"
		}
	}
	target := endpoint.Text
	resource := target
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		resource = target[:i]
	}
	if !endpoint.Literal {
		target = "an endpoint the guard could not read"
	}
	switch {
	case method == "GET" || (endpoint.Literal && isDiscussion(method, endpoint.Text, fields && !other)):
		return hook.Verdict{}, false
	case method == "DELETE" && endpoint.Literal && repoEndpoint.MatchString(resource):
		return hook.Denied("[BLOCKED] gh api DELETE " + target + " removes the repository for good, and is " +
			"not run from an agent. Nothing was deleted. If it is really intended, the user has to run it themselves."), true
	case endpoint.Literal && strings.TrimPrefix(endpoint.Text, "/") == "graphql":
		if !mutation {
			return hook.Verdict{}, false
		}
		return hook.Asked("gh api graphql with a mutation, or a query or body read from a file, can write to GitHub - allow?"), true
	}
	return hook.Asked(fmt.Sprintf("gh api %s %s writes to GitHub - allow?", method, target)), true
}
