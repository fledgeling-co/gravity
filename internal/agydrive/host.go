package agydrive

import (
	"context"
	"fmt"

	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/runtime"
	"github.com/lprhodes/gravity/internal/tools"
)

// GatedHost serves gravity's tools to a driven agy and is the security boundary
// of MODEL-9: it runs gravity's permission gate (§12.2) before the executor, so
// agy's auto-approval (--dangerously-skip-permissions) cannot drive an edit or a
// command the mode forbids. It implements toolserver.Host.
//
// Driving agy is autonomous: there is no one to answer an approval prompt, so a
// call the mode marks NeedsApproval is refused (returned as an error result the
// model sees), exactly as a headless run refuses rather than blocking. Run with
// permission mode auto to let edits and commands through, or accept-edits for
// edits only; the executor still sandboxes every command (SBX-*) and redacts
// every output (SEC-2) underneath.
type GatedHost struct {
	Exec    *runtime.Executor
	Mode    runtime.PermissionMode
	Surface runtime.ToolSurface
}

// Tools is the declarations agy is offered — gravity's own, from the surface.
func (h *GatedHost) Tools() []tools.FunctionDeclaration { return h.Surface.Declarations() }

// Call gates then runs one tool. A gate refusal is returned as an error result
// (isError true), not a transport error, so agy's model sees why and can adapt.
func (h *GatedHost) Call(ctx context.Context, name string, args map[string]any) (string, bool) {
	switch runtime.Gate(h.Mode, name) {
	case runtime.Deny:
		return fmt.Sprintf("refused: %q is not permitted in %s mode", name, h.Mode), true
	case runtime.NeedsApproval:
		return fmt.Sprintf("refused: %q needs approval, which is unavailable while driving agy autonomously; run with permission mode auto to allow it", name), true
	}
	r := h.Exec.Execute(ctx, model.FunctionCall{Name: name, Args: args})
	return r.Output, r.IsError
}
