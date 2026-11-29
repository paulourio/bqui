// Package compose holds the platform-independent logic of Compose, the
// inline AI edit (docs/compose.md): it builds the prompt with its markers
// and table block, parses the tagged reply, places the answer against the
// snapshot taken at Send and merges it with the user's edits since, and
// holds the agent profiles and the embedded brief. Talking to the agent
// is internal/acp's job; showing the box is the editor's.
package compose
