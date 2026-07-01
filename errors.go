package hush

import "strconv"

// HTTPError is an error carrying an HTTP status code. A handler (or the fn passed
// to Handle) may return one to control the response status; anything else becomes
// a 500.
type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string { return e.Message }

// Errorf builds an *HTTPError. Kept allocation-light: no fmt on the constructor,
// callers pass a ready message.
func NewError(status int, message string) *HTTPError {
	return &HTTPError{Status: status, Message: message}
}

// StatusError returns an *HTTPError with just a status (message = canonical text).
func StatusError(status int) *HTTPError {
	return &HTTPError{Status: status, Message: statusText(status)}
}

// handleError writes err as a response: an *HTTPError uses its own status, anything
// else is a 500.
func handleError(c *Ctx, err error) {
	if he, ok := err.(*HTTPError); ok {
		c.Fail(he.Status, he.Message)
		return
	}
	c.Fail(500, err.Error())
}

func statusText(code int) string {
	switch code {
	case 400:
		return "bad request"
	case 401:
		return "unauthorized"
	case 403:
		return "forbidden"
	case 404:
		return "not found"
	case 405:
		return "method not allowed"
	case 409:
		return "conflict"
	case 422:
		return "unprocessable entity"
	case 429:
		return "too many requests"
	case 500:
		return "internal server error"
	case 503:
		return "service unavailable"
	}
	return "status " + strconv.Itoa(code)
}
