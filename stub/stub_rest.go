package stub

import (
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"reflect"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/x/rkit"
	"github.com/clubpay/ronykit/x/rkit/reflector"

	"github.com/valyala/fasthttp"
)

type RESTResponseHandler func(ctx context.Context, r RESTResponse) *Error

type RESTResponse interface {
	StatusCode() int
	GetBody() []byte
	GetHeader(key string) string
}

type RESTPreflightHandler func(r *fasthttp.Request)

type RESTCtx struct {
	cfg            restConfig
	err            *Error
	handlers       map[int]RESTResponseHandler
	defaultHandler RESTResponseHandler
	r              *reflector.Reflector
	dumpReq        io.Writer
	dumpRes        io.Writer
	timeout        time.Duration
	codec          kit.MessageCodec

	// fasthttp entities
	c    *fasthttp.Client
	uri  *fasthttp.URI
	args *fasthttp.Args
	req  *fasthttp.Request
	res  *fasthttp.Response
}

func (hc *RESTCtx) SetMethod(method string) *RESTCtx {
	hc.req.Header.SetMethod(method)

	return hc
}

func (hc *RESTCtx) SetPath(path string) *RESTCtx {
	hc.uri.SetPath(path)

	return hc
}

func (hc *RESTCtx) SetPathF(format string, args ...any) *RESTCtx {
	hc.uri.SetPath(fmt.Sprintf(format, args...))

	return hc
}

func (hc *RESTCtx) GET(path string) *RESTCtx {
	hc.SetMethod(http.MethodGet)
	hc.SetPath(path)

	return hc
}

func (hc *RESTCtx) POST(path string) *RESTCtx {
	hc.SetMethod(http.MethodPost)
	hc.SetPath(path)

	return hc
}

func (hc *RESTCtx) PUT(path string) *RESTCtx {
	hc.SetMethod(http.MethodPut)
	hc.SetPath(path)

	return hc
}

func (hc *RESTCtx) PATCH(path string) *RESTCtx {
	hc.SetMethod(http.MethodPatch)
	hc.SetPath(path)

	return hc
}

func (hc *RESTCtx) OPTIONS(path string) *RESTCtx {
	hc.SetMethod(http.MethodOptions)
	hc.SetPath(path)

	return hc
}

func (hc *RESTCtx) SetQuery(key, value string) *RESTCtx {
	hc.args.Set(key, value)

	return hc
}

func (hc *RESTCtx) AppendQuery(key, value string) *RESTCtx {
	hc.args.Add(key, value)

	return hc
}

func (hc *RESTCtx) SetQueryMap(kv map[string]string) *RESTCtx {
	for k, v := range kv {
		hc.args.Set(k, v)
	}

	return hc
}

func (hc *RESTCtx) SetHeader(key, value string) *RESTCtx {
	hc.req.Header.Set(key, value)

	return hc
}

func (hc *RESTCtx) SetHeaderMap(kv map[string]string) *RESTCtx {
	for k, v := range kv {
		hc.req.Header.Set(k, v)
	}

	return hc
}

func (hc *RESTCtx) SetContentEncoding(encoding string) *RESTCtx {
	hc.req.Header.SetContentEncoding(encoding)

	return hc
}

func (hc *RESTCtx) SetBody(body []byte) *RESTCtx {
	hc.req.SetBody(body)

	return hc
}

func (hc *RESTCtx) GetBodyWriter() io.Writer {
	return hc.req.BodyWriter()
}

func (hc *RESTCtx) SetGZipBody(body []byte) *RESTCtx {
	_, err := fasthttp.WriteGzip(hc.req.BodyWriter(), body)
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, "FAILED_WRITING_GZIP_BODY")

		return hc
	}

	hc.SetHeader(fasthttp.HeaderContentEncoding, "gzip")

	return hc
}

type RequestCompressionLevel int

const (
	CompressNoCompression      RequestCompressionLevel = flate.NoCompression
	CompressBestSpeed          RequestCompressionLevel = flate.BestSpeed
	CompressBestCompression    RequestCompressionLevel = flate.BestCompression
	CompressDefaultCompression RequestCompressionLevel = 6
	CompressHuffmanOnly        RequestCompressionLevel = -2
)

func (hc *RESTCtx) SetGZipBodyWithLevel(body []byte, lvl RequestCompressionLevel) *RESTCtx {
	_, err := fasthttp.WriteGzipLevel(hc.req.BodyWriter(), body, int(lvl))
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, "FAILED_WRITING_GZIP_BODY")

		return hc
	}

	hc.SetHeader(fasthttp.HeaderContentEncoding, "gzip")

	return hc
}

func (hc *RESTCtx) SetDeflateBody(body []byte) *RESTCtx {
	_, err := fasthttp.WriteDeflate(hc.req.BodyWriter(), body)
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, "FAILED_WRITING_DEFLATE_BODY")

		return hc
	}

	hc.SetHeader(fasthttp.HeaderContentEncoding, "deflate")

	return hc
}

func (hc *RESTCtx) SetDeflateBodyWithLevel(body []byte, lvl RequestCompressionLevel) *RESTCtx {
	_, err := fasthttp.WriteDeflateLevel(hc.req.BodyWriter(), body, int(lvl))
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, "FAILED_WRITING_DEFLATE_BODY")

		return hc
	}

	hc.SetHeader(fasthttp.HeaderContentEncoding, "deflate")

	return hc
}

// SetMultipartForm sets the body of the request to a multipart form. It will reset
// any previous data that was set by SetBody method.
func (hc *RESTCtx) SetMultipartForm(frm *multipart.Form, boundary string) *RESTCtx {
	hc.req.ResetBody()

	err := fasthttp.WriteMultipartForm(hc.req.BodyWriter(), frm, boundary)
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, "FAILED_WRITING_MULTIPART_FORM")

		return hc
	}

	return hc
}

// SetBodyErr is a helper method, which is useful when we want to pass the marshaler function
// directly without checking the error, before passing it to the SetBody method.
// example:
//
//	restCtx.SetBodyErr(json.Marshal(m))
//
// Is equivalent to:
//
//	b, err := json.Marshal(m)
//	if err != nil {
//		// handle err
//	}
//	restCtx.SetBody(b)
func (hc *RESTCtx) SetBodyErr(body []byte, err error) *RESTCtx {
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, err.Error())

		return hc
	}

	return hc.SetBody(body)
}

func (hc *RESTCtx) Run(ctx context.Context) *RESTCtx {
	if hc.err != nil {
		return hc
	}

	// prepare the request
	hc.uri.SetQueryString(hc.args.String())
	hc.req.SetURI(hc.uri)

	for k, v := range hc.cfg.hdr {
		hc.req.Header.Set(k, v)
	}

	if tp := hc.cfg.tp; tp != nil {
		tp.Inject(ctx, restTraceCarrier{r: &hc.req.Header})
	}

	// run preflights
	for _, pre := range hc.cfg.preflights {
		pre(hc.req)
	}

	// execute the request
	err := hc.do(ctx)
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, err.Error())
	}

	if hc.dumpReq != nil {
		_, _ = hc.req.WriteTo(hc.dumpReq) //nolint:errcheck
	}

	if hc.dumpRes != nil {
		_, _ = hc.res.WriteTo(hc.dumpRes) //nolint:errcheck
	}

	// run the response handler if is set
	statusCode := hc.res.StatusCode()
	if hc.err == nil {
		if h, ok := hc.handlers[statusCode]; ok {
			hc.err = h(ctx, hc)
		} else if hc.defaultHandler != nil {
			hc.err = hc.defaultHandler(ctx, hc)
		}
	}

	return hc
}

// do sends the request and honors ctx: it does not send when ctx is already
// done, it caps the stub's read timeout at the ctx deadline, and it returns
// as soon as ctx is canceled. When it returns because of ctx, the returned
// error wraps ctx.Err(), so errors.Is(err, context.DeadlineExceeded) or
// errors.Is(err, context.Canceled) works on the RESTCtx error.
func (hc *RESTCtx) do(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	timeout := hc.timeout
	ctxLimited := false // the ctx deadline ends the request, not the read timeout

	if deadline, ok := ctx.Deadline(); ok {
		if left := time.Until(deadline); left <= timeout {
			timeout, ctxLimited = left, true
		}

		if timeout <= 0 {
			return context.DeadlineExceeded
		}
	}

	// A context that can never be canceled needs no watcher.
	if ctx.Done() == nil {
		return wrapCtxError(ctx, hc.c.DoTimeout(hc.req, hc.res, timeout), ctxLimited)
	}

	// fasthttp has no way to abort a request in flight. To return on
	// cancellation, the request runs in a goroutine on its own copies of the
	// request and response. hc.req and hc.res are pooled and released by
	// Release, so the goroutine must never touch them: if ctx wins, the
	// goroutine keeps running until the request ends (at most timeout) and
	// then releases its own copies.
	req := fasthttp.AcquireRequest()
	hc.req.CopyTo(req)

	res := fasthttp.AcquireResponse()
	done := make(chan error, 1)
	c := hc.c

	go func() {
		done <- c.DoTimeout(req, res, timeout)
	}()

	select {
	case err := <-done:
		res.CopyTo(hc.res)
		fasthttp.ReleaseRequest(req)
		fasthttp.ReleaseResponse(res)

		return wrapCtxError(ctx, err, ctxLimited)
	case <-ctx.Done():
		go func() {
			<-done
			fasthttp.ReleaseRequest(req)
			fasthttp.ReleaseResponse(res)
		}()

		return ctx.Err()
	}
}

// wrapCtxError adds the ctx error to a request error that ctx caused, so callers
// see why the call ended. With ctxLimited, the request timer and the ctx timer
// end at the same time, and the request can time out while ctx.Err() is still
// nil. That timeout is the ctx deadline too.
func wrapCtxError(ctx context.Context, err error, ctxLimited bool) error {
	if err == nil {
		return nil
	}

	ctxErr := ctx.Err()
	if ctxErr == nil && ctxLimited && errors.Is(err, fasthttp.ErrTimeout) {
		ctxErr = context.DeadlineExceeded
	}

	if ctxErr == nil {
		return err
	}

	return fmt.Errorf("%w: %w", ctxErr, err)
}

// Err returns the error if any occurred during the execution.
func (hc *RESTCtx) Err() *Error {
	if hc.err == nil {
		return nil
	}

	return hc.err
}

// Error returns the error if any occurred during the execution.
func (hc *RESTCtx) Error() error {
	if hc.err == nil {
		return nil
	}

	return hc.err
}

// StatusCode returns the status code of the response
func (hc *RESTCtx) StatusCode() int { return hc.res.StatusCode() }

// GetHeader returns the header value for the key in the response
func (hc *RESTCtx) GetHeader(key string) string {
	return string(hc.res.Header.Peek(key))
}

// GetBody returns the body, but please note that the returned slice is only valid until
// Release is called. If you need to use the body after releasing RESTCtx then
// use CopyBody method.
func (hc *RESTCtx) GetBody() []byte {
	if hc.err != nil {
		return nil
	}

	return hc.res.Body()
}

func (hc *RESTCtx) GetUncompressedBody() ([]byte, error) {
	if hc.err != nil {
		return nil, hc.err
	}

	return hc.res.BodyUncompressed()
}

// ReadResponseBody reads the response body to the provided writer.
// It MUST be called after Run or AutoRun.
func (hc *RESTCtx) ReadResponseBody(w io.Writer) *RESTCtx {
	if hc.err != nil {
		return hc
	}

	_, err := w.Write(hc.res.Body())
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, "CANNOT_READ_RESPONSE_BODY")
	}

	return hc
}

func (hc *RESTCtx) ReadUncompressedResponseBody(w io.Writer) *RESTCtx {
	if hc.err != nil {
		return hc
	}

	body, err := hc.res.BodyUncompressed()
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, "FAILED_READING_BODY")

		return hc
	}

	_, err = w.Write(body)
	if err != nil {
		hc.err = WrapErrorOr(err, http.StatusInternalServerError, "FAILED_WRITING_UNCOMPRESSED_BODY")
	}

	return hc
}

// CopyBody copies the body to `dst`. It creates a new slice and returns it if dst is nil.
func (hc *RESTCtx) CopyBody(dst []byte) []byte {
	if hc.err != nil {
		return nil
	}

	dst = append(dst[:0], hc.res.Body()...)

	return dst
}

// Release frees the allocated internal resources to be re-used.
// You MUST NOT refer to any method of this object after calling this method, if
// you call any method after Release has been called, the result is unpredictable.
func (hc *RESTCtx) Release() {
	fasthttp.ReleaseArgs(hc.args)
	fasthttp.ReleaseURI(hc.uri)
	fasthttp.ReleaseRequest(hc.req)
	fasthttp.ReleaseResponse(hc.res)
}

func (hc *RESTCtx) SetResponseHandler(statusCode int, h RESTResponseHandler) *RESTCtx {
	hc.handlers[statusCode] = h

	return hc
}

func (hc *RESTCtx) SetOKHandler(h RESTResponseHandler) *RESTCtx {
	hc.handlers[http.StatusOK] = h
	hc.handlers[http.StatusCreated] = h
	hc.handlers[http.StatusAccepted] = h

	return hc
}

func (hc *RESTCtx) DefaultResponseHandler(h RESTResponseHandler) *RESTCtx {
	hc.defaultHandler = h

	return hc
}

func (hc *RESTCtx) DumpResponse() string {
	return hc.res.String()
}

// DumpResponseTo accepts a writer and will write the response dump to it when Run is
// executed.
// Example:
//
//	httpCtx := s.REST().
//								DumpRequestTo(os.Stdout).
//								DumpResponseTo(os.Stdout).
//								GET("https//google.com").
//								Run(ctx)
//	defer httpCtx.Release()
//
// **YOU MUST NOT USE httpCtx after httpCtx.Release() is called.**
func (hc *RESTCtx) DumpResponseTo(w io.Writer) *RESTCtx {
	hc.dumpRes = w

	return hc
}

func (hc *RESTCtx) DumpRequest() string {
	if hc.err != nil {
		return hc.err.Error()
	}

	return hc.req.String()
}

// DumpRequestTo accepts a writer and will write the request dump to it when Run is
// executed.
//
// Please refer to DumpResponseTo
func (hc *RESTCtx) DumpRequestTo(w io.Writer) *RESTCtx {
	hc.dumpReq = w

	return hc
}

// AutoRun is a helper method, which fills the request based on the input arguments.
// It checks the route which is a path pattern, and fills the dynamic url params based on
// the `m`'s `tag` keys.
// Example:
//
//	type Request struct {
//			ID int64 `json:"id"`
//			Name string `json:"name"`
//	}
//
// AutoRun(
//
//		context.Background(),
//	  "/something/:id/:name",
//	  kit.JSON,
//	  &Request{ID: 10, Name: "customName"},
//
// )
//
// Is equivalent to:
//
// SetPath("/something/10/customName").
// Run(context.Background())
func (hc *RESTCtx) AutoRun(
	ctx context.Context, route string, enc kit.Encoding, m kit.Message,
) *RESTCtx {
	switch enc.Tag() {
	default:
	case kit.JSON.Tag():
		hc.SetHeader("Content-Type", "application/json")
	case kit.Proto.Tag():
		hc.SetHeader("Content-Type", "application/protobuf")
	}

	ref := hc.r.Load(m, enc.Tag())

	fields, ok := ref.ByTag(enc.Tag())
	if !ok {
		fields = ref.Obj()
	}

	usedParams := map[string]struct{}{}
	path := fillParams(
		route,
		func(key string) string {
			usedParams[key] = struct{}{}

			v := fields.Get(m, key)
			if v == nil {
				return "_"
			}

			return fmt.Sprintf("%v", v)
		},
	)
	hc.SetPath(path)

	switch rkit.B2S(hc.req.Header.Method()) {
	case http.MethodGet:
		fields.WalkFields(
			func(key string, _ reflector.FieldInfo) {
				_, ok := usedParams[key]
				if ok {
					return
				}

				v := fields.Get(m, key)
				if v == nil {
					return
				}

				vv := reflect.Indirect(reflect.ValueOf(v))
				if !vv.IsValid() {
					return
				}

				switch v := vv.Interface().(type) {
				case nil:
				case []byte:
					hc.SetQuery(key, string(v))
				default:
					switch vv.Kind() {
					default:
						hc.SetQuery(key, fmt.Sprintf("%v", v))
					case reflect.Slice:
						el := vv.Type().Elem().Kind()
						switch {
						default:
							hc.SetQuery(key, fmt.Sprintf("%v", v))
						case el == reflect.String:
							fallthrough
						case el > reflect.Invalid && el < reflect.Complex64:
							for i := range vv.Len() {
								hc.AppendQuery(key, fmt.Sprintf("%v", vv.Index(i).Interface()))
							}
						}
					}
				}
			},
		)
	default:
		reqBody := rkit.Ok(hc.codec.Marshal(m))
		hc.SetBody(reqBody)
	}

	return hc.Run(ctx)
}

type restTraceCarrier struct {
	r *fasthttp.RequestHeader
}

func (t restTraceCarrier) Get(key string) string {
	return string(t.r.Peek(key))
}

func (t restTraceCarrier) Set(key string, value string) {
	t.r.Set(key, value)
}
