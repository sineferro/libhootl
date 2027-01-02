// SPDX-License-Identifier: BSD-3-Clause

package service

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/sineferro/libhootl/redfish/dmtf"
)

// Problem is why a request is refused: a message of DMTF's Base registry.
type Problem struct {
	Status int    // the status of the answer, 0 for 400
	ID     string // the message, such as ActionParameterValueNotInList
	Args   []string
}

// Error names the message.
func (p *Problem) Error() string { return "service: " + p.ID }

func problem(status int, id string, args ...string) *Problem { return &Problem{status, id, args} }

// fail answers with the problem. A message that Base does not have, or with another number of arguments, is a fault of the
// program: the client hears of an internal error.
func (q *request) fail(p *Problem) {
	m, ok := dmtf.BaseMessage(p.ID)
	for i := range len(p.Args) + 1 {
		ok = ok && strings.Contains(m.Text, "%"+strconv.Itoa(i+1)) == (i < len(p.Args))
	}
	if !ok {
		q.internal("there is no such message, or it takes other arguments", p)
		return
	}
	status := p.Status
	if status == 0 {
		status = http.StatusBadRequest
	}
	id, text := dmtf.BaseRegistry+"."+p.ID, m.Fill(p.Args...)
	b, err := json.Marshal(map[string]any{"error": map[string]any{
		"code": id, "message": text,
		"@Message.ExtendedInfo": []any{map[string]any{
			"@odata.type": "#Message.v1_3_1.Message", "MessageId": id, "Message": text,
			"MessageArgs": append([]string{}, p.Args...), "MessageSeverity": m.Severity, "Resolution": m.Resolution,
		}},
	}})
	if err != nil {
		q.log.Error("an error cannot be written", "error", err)
		q.w.WriteHeader(status)
		return
	}
	q.send(status, "application/json", b)
}

func (q *request) internal(what string, err error) {
	q.log.Error(what, "method", q.r.Method, "path", q.path, "error", describe(err))
	q.fail(problem(http.StatusInternalServerError, "InternalError"))
}

// describe is the text of an error for the log, with the message and arguments of a Problem.
func describe(err error) string {
	if p, ok := err.(*Problem); ok { //nolint:errorlint // only our own is passed as it is
		return p.Error() + " " + strings.Join(p.Args, ", ")
	}
	return err.Error()
}

// notFound answers for a path without a resource. One that the program has but that cannot be written is its fault.
func (q *request) notFound() {
	if q.broken {
		q.fail(problem(http.StatusInternalServerError, "InternalError"))
		return
	}
	segments := strings.Split(q.path, "/")
	name := segments[len(segments)-1]
	parent := ""
	if len(segments) > 1 {
		parent = segments[len(segments)-2]
	}
	q.fail(problem(http.StatusNotFound, "ResourceNotFound", parent, name))
}

func (q *request) notAllowed(allow string) {
	q.w.Header().Set("Allow", allow)
	q.fail(problem(http.StatusMethodNotAllowed, "OperationNotAllowed"))
}
