package core

// RepoRules is what a repo's own CI and pull request checks ask of a change, read on the host from the default branch (never
// from the change). Every field is text a repo wrote: it is shown to the planner, the builder and
// the reviewer as data, and Hexaship can only add lines to a pull request's description from it. It never widens what a box, the builder or Hexaship may do.
type RepoRules struct {
	Workflows []Workflow      // .github/workflows on the default branch
	Required  []string        // the checks the default branch requires, as GitHub says
	Known     bool            // Required could be read
	Protected []ProtectedRule // paths only a named person may approve (PROTECTED, CODEOWNERS)
	Body      []BodyRule      // lines the checks read from the pull request's description
	// Unreadable says the rules could not be read, which is not the same as a repo that has none.
	Unreadable bool
}

type Workflow struct {
	File string   // .github/workflows/policy.yml
	Name string   // its name: line, or the file name
	On   []string // the events it runs on
	Jobs []string // job names (the check names GitHub shows)
}

type ProtectedRule struct {
	Glob   string
	Owners []string // logins without @
	Source string   // PROTECTED or CODEOWNERS
}

// BodyRule is one line a check reads from the description, such as "Intent: docs/intents/<ticket>.md".
type BodyRule struct {
	Key      string   // "Intent"
	Forms    []string // what may follow the key, as the repo wrote it: "docs/intents/<ticket>-<slug>.md"
	Owner    bool     // only a person may write it (an approval): Hexaship never does, it lists it for the person
	Source   string   // file:line where it was read
	Protects bool     // tied to protected paths: needed when a change touches one
}

// PRLine is a line Hexaship puts in the description for a body rule.
type PRLine struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}
