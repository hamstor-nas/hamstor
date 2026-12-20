// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/hamstor-nas/hamstor/internal/audit"
	"github.com/hamstor-nas/hamstor/internal/auth"
	"github.com/hamstor-nas/hamstor/internal/httpjson"
	"github.com/hamstor-nas/hamstor/internal/sysexec"
	"github.com/hamstor-nas/hamstor/internal/zfs"
)

// Wiping a drive: POST /api/drives/{id}/wipe, with "dry_run" only a preview.
// It removes signatures and partition tables so that the drive can be used for
// a new pool; it is no secure erase.
//
// The client names the drive by its opaque ID. Its by-id path, what it is used
// for and what is on it are read fresh, for the preview and again under the
// lock right before the first command. Logs carry the kernel name and the
// types of the signatures only.

// WipeTimeout bounds all commands of a wipe together.
const WipeTimeout = 60 * time.Second

// wipeGrace is how long a request waits beyond that for a process that cannot
// be killed (stuck in the kernel).
const wipeGrace = 5 * time.Second

// assessTimeout bounds the checks before the first command.
const assessTimeout = 30 * time.Second

// AuditWipe is the audit action.
const AuditWipe = "drive.wipe"

const maxWipeBody = 1 << 10

// Error codes of the wipe; the confirmation uses those of the pool actions.
const (
	CodeNotWipeable    = "drive_not_wipeable"
	CodeWipeFailed     = "wipe_failed"
	CodeWipeIncomplete = "wipe_incomplete"
	CodeWipeTimeout    = "wipe_timeout"
)

// WiperOptions are the parts of the program a wipe needs.
type WiperOptions struct {
	// Pools reads the state of all pools now.
	Pools func(context.Context) zfs.Status
	// Lock reserves a drive by its opaque ID, also against pool creation
	// and replace.
	Lock func(id string) (unlock func(), ok bool)
	// Refresh is called after a wipe changed a drive.
	Refresh func()
	Audit   *audit.Logger
	Log     *slog.Logger
}

// Wiper serves the wipe endpoint.
type Wiper struct {
	svc *Service
	WiperOptions
	// runner has no timeout of its own: the deadline of the wipe counts.
	runner         sysexec.Runner
	exclusive      func(path string) error
	identify       func(*http.Request) (user, ip string)
	timeout, grace time.Duration
}

// NewWiper returns the wipe endpoint for the drives of svc.
func NewWiper(svc *Service, o WiperOptions) *Wiper {
	return &Wiper{
		svc: svc, WiperOptions: o, runner: sysexec.ExecRunner{}, exclusive: openExclusive,
		identify: func(r *http.Request) (string, string) {
			sess, _ := auth.SessionFrom(r.Context())
			return sess.Username, auth.PeerIP(r)
		},
		timeout: WipeTimeout, grace: wipeGrace,
	}
}

// openExclusive fails if the kernel uses the disk or one of its partitions,
// also in ways lsblk does not show (e.g. the second disk of a mounted btrfs, or
// a mount in a container). It changes nothing.
func openExclusive(path string) error {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_EXCL|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	return syscall.Close(fd)
}

type wipeRequest struct {
	DryRun       bool   `json:"dry_run"`
	USBConfirmed bool   `json:"usb_confirmed"`
	Confirm      bool   `json:"confirm"`
	ConfirmName  string `json:"confirm_name"`
}

// WipePreview is the answer to a dry run.
type WipePreview struct {
	ID string `json:"id"`
	// Device is the kernel name, which has to be typed to confirm.
	Device  string      `json:"device"`
	Model   string      `json:"model"`
	Size    uint64      `json:"size"`
	USB     bool        `json:"usb"`
	Confirm string      `json:"confirm"`
	Found   []Signature `json:"found"`
	// Commands are the exact command lines, for display.
	Commands []string `json:"commands"`
}

// WipeResult is the answer after a wipe.
type WipeResult struct {
	Device  string      `json:"device"`
	Result  string      `json:"result"`
	Removed []Signature `json:"removed"`
}

// wipeError is a refused or failed wipe and its JSON answer.
type wipeError struct {
	status  int
	refused bool

	Code string `json:"error"`
	// Message is the output of a program or what is left on the drive.
	Message string `json:"message,omitempty"`
	// Reason says why the drive cannot be wiped, Message may add to it.
	Reason string `json:"reason,omitempty"`
	Device string `json:"device,omitempty"`
	// Left is what a wipe did not remove.
	Left []Signature `json:"left,omitempty"`
}

func (e *wipeError) Error() string {
	msg := e.Code
	for _, s := range []string{e.Reason, e.Message} {
		if s != "" {
			msg += ": " + s
		}
	}
	return msg
}

func refuse(status int, code string) *wipeError {
	return &wipeError{status: status, refused: true, Code: code}
}

// Routes registers the endpoint (behind the session middleware, which also
// checks the CSRF token).
func (w *Wiper) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/drives/{id}/wipe", w.HandleWipe)
}

var opaqueIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// HandleWipe serves POST /api/drives/{id}/wipe. Every request with a valid ID
// that is no dry run gets one audit entry.
func (w *Wiper) HandleWipe(rw http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !opaqueIDPattern.MatchString(id) {
		httpjson.Error(rw, http.StatusBadRequest, CodeInvalidID)
		return
	}
	var req wipeRequest
	if we := decodeWipe(r, &req); we != nil {
		httpjson.Write(rw, we.status, we)
		return
	}
	if req.DryRun {
		w.dryRun(rw, r, id)
		return
	}
	user, ip := w.identify(r)
	t, we := w.run(r, id, req)
	entry := audit.Entry{User: user, SourceIP: ip, Action: AuditWipe, Target: "unknown"}
	if t != nil {
		entry.Target = t.disk.name
		entry.Details = []slog.Attr{slog.String("signatures", signatureTypes(t.found))}
	}
	if we != nil {
		entry.Err, entry.Refused = we, we.refused
	}
	w.Audit.Record(entry)
	if we != nil {
		httpjson.Write(rw, we.status, we)
		return
	}
	httpjson.Write(rw, http.StatusOK, WipeResult{Device: t.disk.name, Result: audit.ResultSuccess, Removed: t.found})
}

func decodeWipe(r *http.Request, req *wipeRequest) *wipeError {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return refuse(http.StatusUnsupportedMediaType, httpjson.CodeBadRequest)
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxWipeBody))
	dec.DisallowUnknownFields()
	if dec.Decode(req) != nil {
		return refuse(http.StatusBadRequest, httpjson.CodeBadRequest)
	}
	return nil
}

func (w *Wiper) dryRun(rw http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), assessTimeout)
	defer cancel()
	t, we := w.assess(ctx, id)
	if we != nil {
		httpjson.Write(rw, we.status, we)
		return
	}
	p := WipePreview{ID: id, Device: t.disk.name, Model: t.info.Model, Size: t.info.Size, USB: t.usb,
		Confirm: zfs.ConfirmTyped, Found: t.found}
	for _, c := range t.commands() {
		p.Commands = append(p.Commands, zfs.Preview(c.path, c.args))
	}
	httpjson.Write(rw, http.StatusOK, p)
}

// wipeTarget is a drive that was checked.
type wipeTarget struct {
	disk  wipeDevice
	parts []wipeDevice
	info  zfs.Disk // for messages: kernel name, by-id path, serial number
	usb   bool
	found []Signature
}

func (t *wipeTarget) commands() []command { return wipeCommands(t.disk, t.info.Size, t.parts) }

// assess reads the drive, its use and its signatures now. It only reads. The
// target is also returned with a refusal, as far as it is known.
func (w *Wiper) assess(ctx context.Context, id string) (*wipeTarget, *wipeError) {
	st := w.Pools(ctx)
	tr, err := w.svc.readTree(ctx)
	if err != nil {
		w.Log.Warn("reading the drives for a wipe failed", "error", zfs.DiskMessage(err, zfs.Disk{}))
		return nil, &wipeError{status: http.StatusInternalServerError, Code: CodeListFailed}
	}
	var dk disk
	for _, d := range tr.disks {
		if opaqueID(tr.byID[d.Path]) == id {
			dk = d
		}
	}
	if dk.Name == "" {
		return nil, refuse(http.StatusNotFound, CodeNotFound)
	}
	dev := tr.devs[dk.Name]
	t := &wipeTarget{disk: wipeDevice{name: dk.Name, byID: tr.byID[dk.Path]}, usb: dk.Tran == "usb", found: signatures(dev, nil),
		info: zfs.Disk{Name: dk.Name, Model: dk.Model, Serial: dk.Serial, Size: dk.Size, ByID: tr.byID[dk.Path]}}
	notNow := func(reason, detail string) *wipeError {
		return &wipeError{status: http.StatusConflict, refused: true, Code: CodeNotWipeable, Reason: reason, Message: detail, Device: dk.Name}
	}
	uses := mapPools(tr.disks, PoolVdevsFromZFS(st), w.svc.eval)
	if reason, detail := w.svc.wipeReason(tr, dk, uses[dk.Name], st.Error == ""); reason != "" {
		return t, notNow(reason, detail)
	}
	if err := w.exclusive(t.disk.byID); errors.Is(err, syscall.EBUSY) {
		return t, notNow(NotInUse, "")
	} else if err != nil {
		return t, notNow(NotKnown, "")
	}

	for _, p := range partitions(dev) {
		t.parts = append(t.parts, wipeDevice{name: p.Name, byID: tr.partByID(dk, p)})
	}
	probed, we := w.probe(ctx, t)
	if we != nil {
		return t, we
	}
	t.found = signatures(dev, probed)
	// Without ZFS, zpool cannot run; wipefs removes these signatures too.
	for _, s := range t.found {
		if s.Type != sigZFS || !st.Available {
			continue
		}
		t.disk.zfs = t.disk.zfs || s.Device == t.disk.name
		for i := range t.parts {
			t.parts[i].zfs = t.parts[i].zfs || s.Device == t.parts[i].name
		}
	}
	return t, nil
}

// probe asks wipefs for all signatures; lsblk only knows the main one.
func (w *Wiper) probe(ctx context.Context, t *wipeTarget) (map[string][]Signature, *wipeError) {
	c := probeCommand(t.disk, t.parts)
	out, err := w.runner.Run(ctx, c.path, c.args...)
	var probed map[string][]Signature
	if err == nil {
		probed, err = parseWipefs(out, append([]wipeDevice{t.disk}, t.parts...)...)
	}
	if err != nil {
		return nil, &wipeError{status: http.StatusInternalServerError, Code: CodeListFailed, Message: zfs.DiskMessage(err, t.info), Device: t.disk.name}
	}
	return probed, nil
}

// run checks the request and wipes the drive.
func (w *Wiper) run(r *http.Request, id string, req wipeRequest) (*wipeTarget, *wipeError) {
	unlock, ok := w.Lock(id)
	if !ok {
		return nil, refuse(http.StatusConflict, zfs.CodeActionInProgress)
	}
	// The client may go away; the commands still run to their end.
	base := context.WithoutCancel(r.Context())
	t, we := w.check(base, id, req)
	if we != nil {
		unlock()
		return t, we
	}

	ctx, cancel := context.WithTimeout(base, w.timeout)
	done := make(chan *wipeError, 1)
	go func() {
		defer cancel()
		done <- w.execute(ctx, id, t)
	}()
	warn := func(msg string, we *wipeError) {
		w.Log.Warn(msg, "action", AuditWipe, "device", t.disk.name, "signatures", signatureTypes(t.found), "error", we.Error())
	}
	timer := time.NewTimer(w.timeout + w.grace)
	defer timer.Stop()
	select {
	case we := <-done:
		unlock()
		if we != nil {
			warn("wiping a drive failed", we)
		}
		w.Refresh()
		return t, we
	case <-timer.C:
		we := &wipeError{status: http.StatusGatewayTimeout, Code: CodeWipeTimeout, Device: t.disk.name,
			Message: fmt.Sprintf("not finished within %s and may still be running", w.timeout)}
		warn("wiping a drive did not end in time; the drive stays locked until it ends", we)
		go func() {
			if late := <-done; late != nil {
				warn("wiping a drive ended after its timeout", late)
			} else {
				w.Log.Info("wiping a drive ended after its timeout", "action", AuditWipe, "device", t.disk.name, "result", audit.ResultSuccess)
			}
			unlock()
			w.Refresh()
		}()
		return t, we
	}
}

// check makes all checks, the state of the drive last.
func (w *Wiper) check(base context.Context, id string, req wipeRequest) (*wipeTarget, *wipeError) {
	ctx, cancel := context.WithTimeout(base, assessTimeout)
	defer cancel()
	t, we := w.assess(ctx, id)
	switch {
	case we != nil:
		return t, we
	case !req.Confirm || req.ConfirmName == "":
		return t, refuse(http.StatusBadRequest, zfs.CodeConfirmationRequired)
	case req.ConfirmName != t.disk.name:
		return t, refuse(http.StatusBadRequest, zfs.CodeConfirmationMismatch)
	case t.usb && !req.USBConfirmed:
		return t, refuse(http.StatusBadRequest, zfs.CodeUSBNotConfirmed)
	}
	return t, nil
}

// execute runs the commands and then looks at the drive again.
func (w *Wiper) execute(ctx context.Context, id string, t *wipeTarget) *wipeError {
	fail := func(err error) *wipeError {
		if ctx.Err() != nil {
			return &wipeError{status: http.StatusGatewayTimeout, Code: CodeWipeTimeout, Device: t.disk.name,
				Message: fmt.Sprintf("not finished within %s", w.timeout)}
		}
		return &wipeError{status: http.StatusInternalServerError, Code: CodeWipeFailed, Device: t.disk.name, Message: zfs.DiskMessage(err, t.info)}
	}
	run := func(c command) error {
		_, err := w.runner.Run(ctx, c.path, c.args...)
		return err
	}
	for _, c := range t.commands() {
		if ctx.Err() != nil { // the last one hung but ended well
			return fail(ctx.Err())
		}
		err := run(c)
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return fail(err)
		case c.path == zfs.ZpoolPath && noLabel(err):
			// Only the remains of a label; wipefs removes them.
		case c.path == BlockdevPath:
			// udev may still have the disk open. If it does not work the
			// second time either, the check below sees the partitions.
			_ = run(settle)
			_ = run(c)
		case c.path == UdevadmPath:
			// Not settled in time; the check below decides.
		default:
			return fail(err)
		}
	}

	left, err := w.leftOn(ctx, id, t)
	if err != nil {
		return fail(err)
	}
	if len(left) > 0 {
		var names []string
		for _, s := range left {
			names = append(names, s.Device+" "+s.Type)
		}
		return &wipeError{status: http.StatusInternalServerError, Code: CodeWipeIncomplete, Device: t.disk.name,
			Message: "still there: " + strings.Join(names, ", "), Left: left}
	}
	return nil
}

// noLabel reports whether zpool labelclear found no label it could read. Any
// other failure, above all "is a member (ACTIVE) of pool", ends the wipe.
func noLabel(err error) bool {
	var ce *sysexec.CommandError
	return errors.As(err, &ce) && strings.Contains(ce.Stderr, "failed to read label")
}

// leftOn reads the drive again and returns what is still on it.
func (w *Wiper) leftOn(ctx context.Context, id string, t *wipeTarget) ([]Signature, error) {
	tr, err := w.svc.readTree(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range tr.disks {
		if opaqueID(tr.byID[d.Path]) != id {
			continue
		}
		probed, we := w.probe(ctx, &wipeTarget{disk: t.disk, info: t.info})
		if we != nil {
			return nil, errors.New(we.Message)
		}
		return signatures(tr.devs[d.Name], probed), nil
	}
	return nil, errors.New("the drive is gone")
}
