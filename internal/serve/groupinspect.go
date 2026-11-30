package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"defios.com/internal/group"
)

// groupInspectDescription tells the model what group_inspect does
// (ADR 0049).
const groupInspectDescription = "Read this Group's status and its Roster Nodes, as JSON: " +
	`{"status":"pending|valid","roster":[{"node_id":"<Node ID>","display_name":"…","reachable":true|false,"you":true}]}. ` +
	"you marks your own Node. reachable means that Node's serve answered on the tailnet just now, " +
	"not that a person is there to accept: a Node may be reachable with no one at it, and one that is not may come back. Read-only."

// groupInspectSchema is group_inspect's input: none.
var groupInspectSchema = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)

// groupInspectRow is one Roster Node as group_inspect gives it: no public
// keys.
type groupInspectRow struct {
	NodeID      string `json:"node_id"`
	DisplayName string `json:"display_name"`
	Reachable   bool   `json:"reachable"`
	You         bool   `json:"you,omitempty"`
}

// groupInspectTool is group_inspect: the served Group's status and each
// Roster Node's reachability as they are when called, as
// `defios group inspect` reads them, without the public keys.
func (s *server) groupInspectTool(ctx context.Context, input json.RawMessage) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	var in struct{}
	if len(bytes.TrimSpace(input)) > 0 && dec.Decode(&in) != nil {
		return "", errors.New("its input must be {}")
	}
	rec, ok := s.slot.Current()
	if !ok {
		return "", errors.New("your Node has no Group yet")
	}
	v := struct {
		Status group.Status      `json:"status"`
		Roster []groupInspectRow `json:"roster"`
	}{Status: rec.Status(), Roster: []groupInspectRow{}}
	for _, n := range s.rosterReach(ctx, rec.Roster()) {
		v.Roster = append(v.Roster, groupInspectRow{NodeID: n.NodeID.String(), DisplayName: n.DisplayName, Reachable: n.Reachable, You: n.NodeID == s.opts.Node.NodeID})
	}
	return toolJSON(v)
}
