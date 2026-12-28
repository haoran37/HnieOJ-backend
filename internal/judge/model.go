package judge

const (
	StatusPending             = -10
	StatusCompiling           = -9
	StatusRunning             = -8
	StatusAccepted            = 0
	StatusRuntimeError        = 1
	StatusCompileError        = 2
	StatusWrongAnswer         = 3
	StatusTimeLimitExceeded   = 4
	StatusMemoryLimitExceeded = 5
	StatusSystemError         = 6
	StatusJudgementFailed     = 7
	StatusInvalidInteraction  = 8
)

type Program struct {
	Language         string `json:"language"`
	Source           string `json:"source"`
	ArtifactFileID   string `json:"artifactFileId"`
	TimeLimit        int64  `json:"timeLimit"`
	MemoryLimit      int64  `json:"memoryLimit"`
	StackLimit       int64  `json:"stackLimit"`
	OutputLimit      int64  `json:"outputLimit"`
	Protocol         string `json:"protocol"`
	ArgumentTemplate string `json:"argumentTemplate"`
}

func StatusText(status int) string {
	switch status {
	case StatusOutputLimitExceeded:
		return "Output Limit Exceeded"
	case StatusPending:
		return "Pending"
	case StatusCompiling:
		return "Compiling"
	case StatusRunning:
		return "Running"
	case StatusAccepted:
		return "Accepted"
	case StatusRuntimeError:
		return "Runtime Error"
	case StatusCompileError:
		return "Compile Error"
	case StatusWrongAnswer:
		return "Wrong Answer"
	case StatusTimeLimitExceeded:
		return "Time Limit Exceeded"
	case StatusMemoryLimitExceeded:
		return "Memory Limit Exceeded"
	case StatusSystemError:
		return "System Error"
	case StatusJudgementFailed:
		return "Judgement Failed"
	case StatusInvalidInteraction:
		return "Invalid Interaction"
	default:
		return "Unknown"
	}
}
