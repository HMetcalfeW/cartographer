package cluster

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	noMessage = "the server gave no message"
)

var (
	errUndecodable = errors.New("the answer cannot be decoded")

	// client-go and apimachinery give these decoding failures no type.
	undecodablePrefixes = []string{"couldn't get version/kind", "serializer for ", "0-length response"}
)

// warningLog takes the Warning headers of the answers. client-go would write each
// one to stderr through klog, whatever the log level, and they are about API
// versions that this tool chose, so the reader can do nothing about them.
type warningLog struct{ seen sync.Map }

func (w *warningLog) HandleWarningHeaderWithContext(ctx context.Context, _ int, _ string, text string) {
	if _, again := w.seen.LoadOrStore(text, nil); !again && text != "" {
		slog.DebugContext(ctx, "Warning from the API server", "text", text)
	}
}

// withoutAnswer removes what client-go copied into err from an answer. A body
// that is not a Status, such as the error page of a proxy, is dropped for the
// status code. What the decoders say of a document quotes it or names Go types,
// so they get one text. A Status keeps its message, on one line because an error is
// printed with its line breaks. httpCode stands in for a code that the Status
// does not have, and is 0 where the answer is not at hand.
func withoutAnswer(err error, httpCode int) error {
	// A Status is read first: its message may say anything.
	var statusErr *apierrors.StatusError
	if !errors.As(err, &statusErr) {
		if undecodable(err) {
			return errUndecodable
		}
		return err
	}
	status := statusErr.ErrStatus
	status.Code = cmp.Or(status.Code, int32(httpCode))
	if status.Message == "" || apierrors.IsUnexpectedServerError(statusErr) {
		status.Message = noMessage
		if status.Code != 0 {
			status.Message = strings.TrimSpace(fmt.Sprintf("%d %s", status.Code, http.StatusText(int(status.Code))))
		}
		status.Details = nil
	}
	status.Message = strings.ReplaceAll(status.Message, "\n", `\n`)
	if status.Message == statusErr.ErrStatus.Message && status.Code == statusErr.ErrStatus.Code {
		return err
	}
	return &apierrors.StatusError{ErrStatus: status}
}

// undecodable reports whether err is that of an answer that arrived and could
// not be decoded.
func undecodable(err error) bool {
	// What failed on the way, such as a sign-in, is not about the answer.
	var sending *url.Error
	if errors.As(err, &sending) {
		return false
	}
	var syntax *json.SyntaxError
	var shape *json.UnmarshalTypeError
	// The error for a document without a kind quotes all of it.
	return runtime.IsMissingKind(err) || errors.As(err, &syntax) || errors.As(err, &shape) ||
		slices.ContainsFunc(undecodablePrefixes, func(prefix string) bool {
			return strings.HasPrefix(err.Error(), prefix)
		})
}
