package supervisor

type ActiveState string

const (
	StateInactive     ActiveState = "inactive"
	StateActivating   ActiveState = "activating"
	StateActive       ActiveState = "active"
	StateDeactivating ActiveState = "deactivating"
	StateFailed       ActiveState = "failed"
	StateReloading    ActiveState = "reloading"
)

func (a ActiveState) Up() bool { return a == StateActive || a == StateReloading }

func (a ActiveState) running() bool { return a != StateInactive && a != StateFailed }

type SubState string

const (
	SubDead         SubState = "dead"
	SubFailed       SubState = "failed"
	SubActive       SubState = "active"
	SubRunning      SubState = "running"
	SubExited       SubState = "exited"
	SubCondition    SubState = "condition"
	SubStartPre     SubState = "start-pre"
	SubStart        SubState = "start"
	SubStartPost    SubState = "start-post"
	SubAutoRestart  SubState = "auto-restart"
	SubStop         SubState = "stop"
	SubStopSigterm  SubState = "stop-sigterm"
	SubStopSigkill  SubState = "stop-sigkill"
	SubStopPost     SubState = "stop-post"
	SubReload       SubState = "reload"
	SubReloadSignal SubState = "reload-signal"
	SubReloadNotify SubState = "reload-notify"
	SubWaiting      SubState = "waiting"
	SubElapsed      SubState = "elapsed"
	SubListening    SubState = "listening"
)

type Result string

const (
	ResultNone               Result = ""
	ResultSuccess            Result = "success"
	ResultCondition          Result = "condition"
	ResultAssert             Result = "assert"
	ResultStartLimitHit      Result = "start-limit-hit"
	ResultResources          Result = "resources"
	ResultExitCode           Result = "exit-code"
	ResultSignal             Result = "signal"
	ResultTimeout            Result = "timeout"
	ResultServiceStartFailed Result = "service-start-failed"
)

type Job string

const (
	JobNone    Job = ""
	JobStart   Job = "start"
	JobStop    Job = "stop"
	JobRestart Job = "restart"
)

type SystemState string

const (
	SystemRunning  SystemState = "running"
	SystemStarting SystemState = "starting"
	SystemDegraded SystemState = "degraded"
	SystemOffline  SystemState = "offline"
)

func SystemStateOf(statuses []UnitStatus) SystemState {
	state := SystemRunning
	for _, s := range statuses {
		if s.Active == StateFailed || s.LoadError != "" {
			return SystemDegraded
		}
		if s.Job != JobNone {
			state = SystemStarting
		}
	}
	return state
}
