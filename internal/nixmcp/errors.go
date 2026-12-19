package nixmcp

import (
	"context"
	"errors"
	"net/http"
	"strconv"
)

type errCode int

const (
	codeError errCode = iota
	codeNotFound
	codeAPIError
	codeTimeout
	codeServiceError
	codeUnavailable
	codeInvalidPath
	codeInvalidFormat
	codeSecurity
	codeNotDirectory
	codeIsDirectory
	codeFileTooLarge
	codeBinaryFile
	codePermission
	codeOSError
	codeFlakeError
	codeNixNotFound
	errCodeCount
)

var errCodeNames = [errCodeCount]string{
	codeError:         "ERROR",
	codeNotFound:      "NOT_FOUND",
	codeAPIError:      "API_ERROR",
	codeTimeout:       "TIMEOUT",
	codeServiceError:  "SERVICE_ERROR",
	codeUnavailable:   "UNAVAILABLE",
	codeInvalidPath:   "INVALID_PATH",
	codeInvalidFormat: "INVALID_FORMAT",
	codeSecurity:      "SECURITY_ERROR",
	codeNotDirectory:  "NOT_DIRECTORY",
	codeIsDirectory:   "IS_DIRECTORY",
	codeFileTooLarge:  "FILE_TOO_LARGE",
	codeBinaryFile:    "BINARY_FILE",
	codePermission:    "PERMISSION_ERROR",
	codeOSError:       "OS_ERROR",
	codeFlakeError:    "FLAKE_ERROR",
	codeNixNotFound:   "NIX_NOT_FOUND",
}

func (c errCode) String() string { return errCodeNames[c] }

type toolError struct {
	code errCode
	msg  string
	err  error
}

func (e *toolError) Error() string { return "Error (" + e.code.String() + "): " + e.msg }

func (e *toolError) Unwrap() error { return e.err }

func fail(code errCode, msg string) error { return &toolError{code: code, msg: msg} }

func failWith(code errCode, msg string, err error) error {
	return &toolError{code: code, msg: msg + ": " + err.Error(), err: err}
}

func asToolError(err error) *toolError {
	if te, ok := errors.AsType[*toolError](err); ok {
		return te
	}
	return &toolError{code: codeError, msg: err.Error(), err: err}
}

type statusError struct{ status int }

func (e *statusError) Error() string { return "HTTP " + strconv.Itoa(e.status) }

func hasStatus(err error, status int) bool {
	se, ok := errors.AsType[*statusError](err)
	return ok && se.status == status
}

func upstreamError(service string, err error) error {
	if se, ok := errors.AsType[*statusError](err); ok && se.status >= http.StatusInternalServerError {
		return &toolError{code: codeServiceError, msg: service + " API temporarily unavailable", err: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return failWith(codeTimeout, service+" API error", err)
	}
	return failWith(codeAPIError, service+" API error", err)
}
