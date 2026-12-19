package nixmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/phix/internal/storepath"
	"github.com/stubbedev/phix/internal/version"
)

const (
	serverName      = "phix-mcp"
	toolCallTimeout = 120 * time.Second
)

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "["+serverName+"] "+format+"\n", args...)
}

type CommandRunner interface {
	Run(ctx context.Context, dir string, argv []string) (stdout, stderr []byte, err error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, dir string, argv []string) (stdout, stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.Bytes(), errOut.Bytes(), err
}

type Effects struct {
	HTTP   Doer
	Runner CommandRunner
	Now    func() time.Time
}

type Server struct {
	http        Doer
	runner      CommandRunner
	now         func() time.Time
	storeDir    string
	channels    *memo[channelData]
	flakeIndex  *memo[string]
	noogle      *memo[[]noogleFunction]
	nixdev      *memo[*nixdevIndex]
	darwin      *memo[[]htmlOption]
	branchHeads *branchHeads
	tools       []tool
}

func New(e Effects) *Server {
	s := &Server{http: e.HTTP, runner: e.Runner, now: e.Now, storeDir: storepath.Dir, tools: toolSet()}
	s.channels = newMemo(cacheTTL, e.Now, s.loadChannels)
	s.flakeIndex = newMemo(cacheTTL, e.Now, s.discoverFlakeIndex)
	s.noogle = newMemo(cacheTTL, e.Now, s.loadNoogle)
	s.nixdev = newMemo(cacheTTL, e.Now, s.loadNixdev)
	s.darwin = newMemo(cacheTTL, e.Now, s.loadDarwinOptions)
	s.branchHeads = newBranchHeads()
	return s
}

func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	transport := &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}}
	if err := s.mcpServer().Run(ctx, transport); err != nil && ctx.Err() == nil {
		return fmt.Errorf("serving MCP over stdio: %w", err)
	}
	return nil
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func (s *Server) mcpServer() *mcp.Server {
	srv := mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: version.Version},
		&mcp.ServerOptions{Instructions: serverInstructions},
	)
	for _, t := range s.tools {
		srv.AddTool(t.def, s.handler(t.parse))
	}
	return srv
}

type command interface {
	run(ctx context.Context, s *Server, roots rootLister) (string, error)
}

type parseFunc func(json.RawMessage) (command, error)

func (s *Server) handler(parse parseFunc) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, cancel := context.WithTimeout(ctx, toolCallTimeout)
		defer cancel()
		return toolResult(s.call(ctx, parse, req.Params.Arguments, requestRoots{req})), nil
	}
}

func (s *Server) call(ctx context.Context, parse parseFunc, args json.RawMessage, roots rootLister) (string, error) {
	cmd, err := parse(args)
	if err != nil {
		return "", err
	}
	return cmd.run(ctx, s, roots)
}

func toolResult(out string, err error) *mcp.CallToolResult {
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: asToolError(err).Error()}}}
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}
}
