package app

// Run kinds (RunSnapshot.Kind).
const (
	RunKindQuery   = "query"   // a query typed or opened in the editor
	RunKindPreview = "preview" // a table or view preview (no job shown)
	RunKindJob     = "job"     // a finished job's results, reopened
)

// ControlInputs is what the window's command states depend on.
type ControlInputs struct {
	// Run is the run shown in the Results pane (nil: none).
	Run *RunSnapshot
	// Exporting is true while an export runs.
	Exporting bool
	// Deriving is true while a derived-column dry-run or job runs.
	Deriving bool
	// SyntaxError is true while the open document has a syntax error.
	SyntaxError bool
	// Draft is true while a draft of a job (Open Job) is open.
	Draft bool
	// Locked is true while the open file is locked (Workspace.Access).
	Locked bool
}

// Controls says which commands are enabled.
type Controls struct {
	// Run covers Run and Run Statement at Cursor: off while a query run
	// in the Results pane is active (Stop cancels it first). A preview or
	// reopened results loading do not block it: a new run replaces them.
	Run bool
	// Stop is on while there is something to cancel.
	Stop bool
	// Format is off when formatting would do nothing: on a syntax error
	// (bqpls returns no edits), and while the file is locked.
	Format bool
	// Edit covers commands that change the editor text: Fix All, Compose
	// here, Insert Reference, Query in Current Query. Off while the file
	// is locked.
	Edit bool
	// JobPlan enables Execution details and Execution graph, which follow
	// the run in Results: its job reported a query plan, or the query is
	// still running and its plan may come, or it is a script (the tabs
	// list its statements). A cache hit, a metadata-only statement or a
	// job cancelled before it started has none.
	JobPlan bool
	// JobInfo enables Job information, which also shows a draft's job:
	// the run has a job, or will have one.
	JobInfo bool
}

// ControlsFor derives the command states from in.
func ControlsFor(in ControlInputs) Controls {
	r := in.Run
	active := r != nil && (r.State == RunRunning || r.State == RunFetching)
	job := r != nil && (r.Job != nil || active && r.Kind != RunKindPreview)
	// A reopened job has finished: its plan is known once it loads.
	plan := r != nil && (r.Stages > 0 || active && r.Kind == RunKindQuery || IsScriptJob(r.JobDetails))

	return Controls{
		Run:     !active || r.Kind != RunKindQuery,
		Stop:    in.Exporting || in.Deriving || active,
		Format:  !in.SyntaxError && !in.Locked,
		Edit:    !in.Locked,
		JobPlan: plan,
		JobInfo: job || in.Draft,
	}
}
