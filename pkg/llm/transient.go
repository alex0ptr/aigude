package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/alex0ptr/aigude/business"
	"google.golang.org/genai"
)

// classify marks an error of the Gemini API that may go away on its own, a rate limit, an error of the server or a
// request that ran past its timeout, as business.ErrTransient. Any other error is returned as it is.
func classify(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", business.ErrTransient, err)
	}
	var api genai.APIError
	if errors.As(err, &api) && (api.Code == http.StatusTooManyRequests || api.Code >= http.StatusInternalServerError) {
		return fmt.Errorf("%w: %w", business.ErrTransient, err)
	}
	return err
}
