package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"felis.lolicon.best/internal/platform"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
)

type storageMethod int

const (
	storageLocal storageMethod = iota
	storageS3
)

// s3Inputs is the operator-entered coordinates for the S3 backend. Only endpoint,
// bucket and region reach felis.toml; the two keys go into a Kubernetes Secret.
type s3Inputs struct {
	endpoint  string
	bucket    string
	region    string
	accessKey string
	secretKey string
}

type storageChooserModel struct {
	rootDomain string

	form          *huh.Form
	choice        storageMethod
	prefill       s3Inputs // pre-filled non-secret fields when re-entering to change storage
	width, height int
}

// Prefill backend selection and non-secret fields; credentials must be reentered.
func newStorageChooserModel(rootDomain string, method storageMethod, prefill s3Inputs) *storageChooserModel {
	m := &storageChooserModel{rootDomain: rootDomain, choice: method, prefill: prefill}
	m.form = m.build()
	return m
}

func (m *storageChooserModel) build() *huh.Form {
	return m.sized(newFelisForm(huh.NewGroup(
		huh.NewSelect[storageMethod]().
			Title("Where should uploaded modpacks be stored?").
			Description("Players submit modpacks for review; approved ones are built from here. Esc leaves the current setting unchanged.").
			Value(&m.choice).
			Options(
				huh.NewOption("Local disk · nothing else to set up", storageLocal),
				huh.NewOption("Object storage · S3-compatible bucket", storageS3),
			),
		// A dim footnote, subordinate to the picker — the connect-chooser pattern.
		huh.NewNote().Description(
			"⚠  Local keeps uploads on this node's disk — simplest, ideal for a single-node install. "+
				"Choose S3 for external object storage (AWS S3, MinIO, Cloudflare R2, …)."),
	)))
}

func (m *storageChooserModel) sized(f *huh.Form) *huh.Form {
	if m.width > 0 {
		return f.WithWidth(m.width).WithHeight(m.height)
	}
	return f
}

func (m *storageChooserModel) setSize(w, h int) {
	m.width, m.height = w, h
	if m.form != nil {
		m.form = m.form.WithWidth(w).WithHeight(h)
	}
}

func (m *storageChooserModel) Init() tea.Cmd { return m.form.Init() }

func (m *storageChooserModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok {
		switch key.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			return m, func() tea.Msg { return storageCancelMsg{} }
		}
	}

	form, cmd := m.form.Update(msg)
	if f, ok := form.(*huh.Form); ok {
		m.form = f
	}
	switch m.form.State {
	case huh.StateCompleted:
		return newStorageModel(m.choice, m.prefill), nil
	case huh.StateAborted:
		return m, tea.Quit
	}
	return m, cmd
}

func (m *storageChooserModel) View() string { return m.form.View() }

// arrowNavOK lets the root repurpose ←/→ to walk the step rail: the picker uses
// ↑/↓, so the horizontal arrows are free.
func (m *storageChooserModel) arrowNavOK() bool { return true }

type storageStep int

const (
	ssForm storageStep = iota // S3 only: collect endpoint/bucket/keys
	ssWorking
	ssDone
	ssError
)

type storageApplyMsg struct{ err error }

// storageResultMsg is the method-agnostic outcome the root advances on, emitted
// once the chosen backend is written and the API has rolled.
type storageResultMsg struct {
	method storageMethod
	detail string
}

// storageBackMsg returns from the storage sub-screen to the chooser.
type storageBackMsg struct{}

// storageCancelMsg leaves the chooser with storage unchanged.
type storageCancelMsg struct{}

func goBackStorage() tea.Cmd { return func() tea.Msg { return storageBackMsg{} } }

type storageModel struct {
	method storageMethod
	step   storageStep
	form   *huh.Form
	sp     spinner.Model
	err    error
	in     s3Inputs

	width, height int
}

func newStorageModel(method storageMethod, in s3Inputs) *storageModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = tuiLabel

	m := &storageModel{method: method, sp: sp, in: in}
	if method == storageS3 {
		m.step = ssForm
		m.form = m.build()
	} else {
		m.step = ssWorking
	}
	return m
}

func (m *storageModel) build() *huh.Form {
	return m.sized(newFelisForm(huh.NewGroup(
		huh.NewNote().
			Title("Object storage (S3-compatible)").
			Description("Enter your bucket and credentials. The keys go into a Kubernetes Secret; only the endpoint and bucket are written to felis.toml."),
		huh.NewInput().
			Title("Endpoint").
			Description("Your S3 API host, e.g. s3.amazonaws.com or minio.example.com:9000 (prefix http:// for a plaintext dev store).").
			Value(&m.in.endpoint).
			Validate(requiredStorageField("endpoint")),
		huh.NewInput().
			Title("Bucket").
			Description("An existing bucket uploads are written to.").
			Value(&m.in.bucket).
			Validate(validateBucketName),
		huh.NewInput().
			Title("Region").
			Description("Optional — leave blank for MinIO / R2.").
			Value(&m.in.region),
		huh.NewInput().
			Title("Access key ID").
			Value(&m.in.accessKey).
			Validate(requiredStorageField("access key ID")),
		huh.NewInput().
			Title("Secret access key").
			EchoMode(huh.EchoModePassword).
			Value(&m.in.secretKey).
			Validate(requiredStorageField("secret access key")),
	)))
}

func (m *storageModel) sized(f *huh.Form) *huh.Form {
	if m.width > 0 {
		return f.WithWidth(m.width).WithHeight(m.height)
	}
	return f
}

func (m *storageModel) setSize(w, h int) {
	m.width, m.height = w, h
	if m.form != nil {
		m.form = m.form.WithWidth(w).WithHeight(h)
	}
}

func (m *storageModel) Init() tea.Cmd {
	if m.method == storageS3 {
		return m.form.Init()
	}
	// Local: the chooser already confirmed the choice, so apply immediately.
	return tea.Batch(m.sp.Tick, m.apply())
}

func (m *storageModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case storageApplyMsg:
		if msg.err != nil {
			m.step, m.err = ssError, msg.err
			return m, nil
		}
		m.step = ssDone
		return m, nil

	case spinner.TickMsg:
		if m.step == ssWorking {
			var cmd tea.Cmd
			m.sp, cmd = m.sp.Update(msg)
			return m, cmd
		}
		return m, nil

	case tea.KeyMsg:
		if handled, model, cmd := m.handleKey(msg); handled {
			return model, cmd
		}
	}

	if m.step == ssForm && m.form != nil {
		form, cmd := m.form.Update(msg)
		if f, ok := form.(*huh.Form); ok {
			m.form = f
		}
		switch m.form.State {
		case huh.StateCompleted:
			m.normalizeInputs()
			m.step = ssWorking
			return m, tea.Batch(m.sp.Tick, m.apply())
		case huh.StateAborted:
			return m, goBackStorage()
		}
		return m, cmd
	}
	return m, nil
}

func (m *storageModel) handleKey(msg tea.KeyMsg) (bool, tea.Model, tea.Cmd) {
	key := msg.String()
	switch m.step {
	case ssForm:
		switch key {
		case "ctrl+c":
			return true, m, tea.Quit
		case "esc":
			return true, m, goBackStorage()
		}
		return false, m, nil
	case ssDone:
		if key == "ctrl+c" || key == "esc" || key == "enter" {
			return true, m, m.emit()
		}
		return true, m, nil
	case ssError:
		switch key {
		case "ctrl+c":
			return true, m, tea.Quit
		case "esc":
			if m.method == storageS3 {
				m.step, m.err = ssForm, nil
				m.form = m.build()
				return true, m, m.form.Init()
			}
			return true, m, goBackStorage()
		case "enter":
			m.step, m.err = ssWorking, nil
			return true, m, tea.Batch(m.sp.Tick, m.apply())
		}
		return true, m, nil
	case ssWorking:
		if key == "ctrl+c" {
			return true, m, tea.Quit
		}
		return true, m, nil
	}
	return false, m, nil
}

func (m *storageModel) apply() tea.Cmd {
	method, in := m.method, m.in
	return func() tea.Msg {
		return storageApplyMsg{err: applyStorageConfig(context.Background(), method, in)}
	}
}

func (m *storageModel) emit() tea.Cmd {
	method, detail := m.method, storageDetail(m.method, m.in)
	return func() tea.Msg {
		return storageResultMsg{method: method, detail: detail}
	}
}

func (m *storageModel) normalizeInputs() {
	m.in.endpoint = strings.TrimSpace(m.in.endpoint)
	m.in.bucket = strings.TrimSpace(m.in.bucket)
	m.in.region = strings.TrimSpace(m.in.region)
	m.in.accessKey = strings.TrimSpace(m.in.accessKey)
	m.in.secretKey = strings.TrimSpace(m.in.secretKey)
}

func (m *storageModel) View() string {
	switch m.step {
	case ssWorking:
		return "  " + m.sp.View() + " " + tuiHint.Render("Saving storage settings and rolling the API…") + "\n"
	case ssDone:
		var b strings.Builder
		if m.method == storageS3 {
			b.WriteString(tuiSuccessBanner("Object storage configured.") + "\n\n")
			b.WriteString(tuiInfo("Uploads → s3://"+m.in.bucket+"  ·  "+m.in.endpoint) + "\n")
		} else {
			b.WriteString(tuiSuccessBanner("Local storage configured.") + "\n\n")
			b.WriteString(tuiInfo("Uploads → "+platform.UploadsLocalPath+" on this node") + "\n")
		}
		b.WriteString("\n" + tuiAction("enter", "continue"))
		return b.String()
	case ssError:
		var b strings.Builder
		b.WriteString(tuiErrorBanner("Could not save storage settings.") + "\n\n")
		if m.err != nil {
			b.WriteString(tuiHint.Render(m.err.Error()) + "\n")
		}
		if m.method == storageS3 {
			b.WriteString("\n" + tuiAction("enter", "retry", "esc", "edit"))
		} else {
			b.WriteString("\n" + tuiAction("enter", "retry", "esc", "back"))
		}
		return b.String()
	default:
		if m.form == nil {
			return ""
		}
		return m.form.View()
	}
}

// arrowNavOK yields the horizontal arrows to the rail except while the S3 form is
// taking text input (where ←/→ move the cursor).
func (m *storageModel) arrowNavOK() bool { return m.step != ssForm }

// storageDetail is the one-line backend recap shown on the summary and in review.
func storageDetail(method storageMethod, in s3Inputs) string {
	if method == storageS3 {
		return "s3://" + in.bucket + "  ·  " + in.endpoint
	}
	return "local disk · " + platform.UploadsLocalPath
}

// requiredStorageField rejects a blank value with a field-named message.
func requiredStorageField(name string) func(string) error {
	return func(s string) error {
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("%s is required", name)
		}
		return nil
	}
}

// Check basic S3 bucket syntax without imposing provider-specific naming rules.
var bucketNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.\-]{1,61}[a-z0-9]$`)

func validateBucketName(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return errors.New("bucket is required")
	}
	if !bucketNameRE.MatchString(s) {
		return errors.New("bucket must be 3–63 chars: lowercase letters, digits, dots or hyphens")
	}
	return nil
}
