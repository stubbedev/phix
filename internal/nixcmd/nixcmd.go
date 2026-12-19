package nixcmd

const (
	Program              = "nix"
	Features             = "nix-command flakes"
	experimentalFeatures = "--extra-experimental-features"

	PrintBuildLogs      = "--print-build-logs"
	PrintBuildLogsShort = "-L"
)

func Argv(args ...string) []string {
	argv := make([]string, 0, 3+len(args))
	argv = append(argv, Program, experimentalFeatures, Features)
	return append(argv, args...)
}
