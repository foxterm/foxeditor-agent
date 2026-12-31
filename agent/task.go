package agent

import (
	"fmt"
	"strings"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// TaskOptions configures RunTask.
//
// When Args is nil, Command is executed through the login shell (or the
// explicit Shell) with "-lc". When Args is non-nil, Command is executed
// directly with exactly those arguments; an empty non-nil list is valid and
// selects direct execution without arguments. Environment overrides are applied
// in both modes.
type TaskOptions struct {
	// WorkspaceRoot is the workspace used for the default working directory.
	WorkspaceRoot string
	// SessionID optionally preselects the task id. The agent generates one when
	// empty and returns it in TaskInfo.
	SessionID string
	// Command is the shell command or executable path. It must not be empty.
	Command string
	// Args optionally selects direct execution and supplies the arguments.
	Args *StringList
	// Cwd is the working directory. Relative paths resolve against WorkspaceRoot.
	Cwd string
	// Env contains optional environment overrides.
	Env *Environment
	// Shell is the shell used in shell mode. Empty uses the login shell.
	Shell string
}

// TaskInfo describes a streaming task.
type TaskInfo struct {
	// SessionID identifies the task session.
	SessionID string
	// Command is the command or executable that was started.
	Command string
	// Mode is "shell" or "direct".
	Mode string
	// Cwd is the resolved working directory.
	Cwd string
	// PID is the process id of the task process.
	PID int
	// StartedAt is the start time in RFC 3339 format, available from list results.
	StartedAt string
}

// TaskList is returned by ListTasks.
type TaskList struct {
	tasks []TaskInfo
}

// Count returns the number of running tasks.
func (l *TaskList) Count() int {
	if l == nil {
		return 0
	}
	return len(l.tasks)
}

// At returns a copy of the task at index, or nil when out of range.
func (l *TaskList) At(index int) *TaskInfo {
	if l == nil || index < 0 || index >= len(l.tasks) {
		return nil
	}
	info := l.tasks[index]
	return &info
}

type taskInfoWire struct {
	SessionID string `json:"sessionId"`
	PID       int    `json:"pid"`
	Command   string `json:"command"`
	Mode      string `json:"mode"`
	Cwd       string `json:"cwd"`
	StartedAt string `json:"startedAt"`
}

type taskListWire struct {
	Tasks []taskInfoWire `json:"tasks"`
}

// RunTask starts a streaming command or executable.
//
// RunTask acknowledges the spawn immediately; stdout and stderr arrive as
// task/output events, and the final exit code arrives as a task/exit event.
// Events can be produced before this method returns. Pass a known SessionID in
// options if you need to correlate early output; otherwise buffer output events
// by SessionID until TaskInfo provides the generated id.
func (s *Session) RunTask(options *TaskOptions) (*TaskInfo, error) {
	if options == nil {
		return nil, fmt.Errorf("task options must not be nil")
	}
	if strings.TrimSpace(options.Command) == "" {
		return nil, fmt.Errorf("command must not be empty")
	}
	var argsPtr *[]string
	if options.Args != nil {
		args := options.Args.snapshot()
		if args == nil {
			args = []string{}
		}
		argsPtr = &args
	}
	payload, err := jsonPayload(struct {
		Command string            `json:"command"`
		Args    *[]string         `json:"args,omitempty"`
		Shell   string            `json:"shell,omitempty"`
		Cwd     string            `json:"cwd,omitempty"`
		Env     map[string]string `json:"env,omitempty"`
	}{
		Command: options.Command,
		Args:    argsPtr,
		Shell:   options.Shell,
		Cwd:     options.Cwd,
		Env:     options.Env.snapshot(),
	})
	if err != nil {
		return nil, err
	}
	response, err := s.doRequest(&RequestOptions{
		Channel:       protocol.ChannelTask,
		Action:        "run",
		SessionID:     options.SessionID,
		WorkspaceRoot: options.WorkspaceRoot,
		PayloadJSON:   payload,
	})
	if err != nil {
		return nil, err
	}
	var wire taskInfoWire
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	return &TaskInfo{
		SessionID: wire.SessionID,
		Command:   wire.Command,
		Mode:      wire.Mode,
		Cwd:       wire.Cwd,
		PID:       wire.PID,
		StartedAt: wire.StartedAt,
	}, nil
}

// CancelTask asks the agent to terminate a task's entire process group.
// The call returns after the cancellation request is accepted; the task/exit
// event reports the final result.
func (s *Session) CancelTask(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id must not be empty")
	}
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelTask,
		Action:      "cancel",
		SessionID:   sessionID,
		PayloadJSON: "{}",
	})
	if err != nil {
		return err
	}
	return responseError(response)
}

// ListTasks returns the tasks owned by this connection.
func (s *Session) ListTasks() (*TaskList, error) {
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelTask,
		Action:      "list",
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire taskListWire
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	result := &TaskList{tasks: make([]TaskInfo, len(wire.Tasks))}
	for i, task := range wire.Tasks {
		result.tasks[i] = TaskInfo{
			SessionID: task.SessionID,
			Command:   task.Command,
			Mode:      task.Mode,
			Cwd:       task.Cwd,
			PID:       task.PID,
			StartedAt: task.StartedAt,
		}
	}
	return result, nil
}
