package providers

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
)

type providerCLIAuthAttempt struct {
	epoch  uint64
	digest [32]byte
	home   string
	view   CLIAuthView
	cancel context.CancelFunc
	kill   func()
	timer  *time.Timer
}

var (
	ansiCSIPattern  = regexp.MustCompile(`\x1b\[[0-9;?=]*[A-Za-z]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][AB012]`)
	deviceCodeRegex = regexp.MustCompile(`\b[A-Z0-9]{4,5}-[A-Z0-9]{4,5}\b`)
	httpsURLRegex   = regexp.MustCompile(`https://[^\s"'<>()]+`)
)

func stripANSI(s string) string {
	return ansiCSIPattern.ReplaceAllString(s, "")
}

func ParseDeviceAuthLine(raw string) (string, string) {
	line := stripANSI(raw)
	verificationURL := ""
	if match := httpsURLRegex.FindString(line); match != "" {
		cleaned := strings.TrimRight(match, ".,;:!?)]}>\"'")
		if u, err := url.Parse(cleaned); err == nil && u.Scheme == "https" && u.User == nil && strings.EqualFold(u.Host, "auth.openai.com") {
			verificationURL = cleaned
		}
	}
	candidateText := line
	if verificationURL != "" {
		candidateText = strings.ReplaceAll(candidateText, verificationURL, " ")
	}
	userCode := ""
	for _, token := range deviceCodeRegex.FindAllString(candidateText, -1) {
		hasLetter := false
		for _, r := range token {
			if r >= 'A' && r <= 'Z' {
				hasLetter = true
				break
			}
		}
		if hasLetter {
			userCode = token
			break
		}
	}
	return verificationURL, userCode
}

// Caller holds s.provider.mu.
func (s *Connections) cliAuthViewLocked() *CLIAuthView {
	a := s.State.cliAuth
	if a == nil {
		return nil
	}
	if a.view.ExpiresAt > 0 && a.view.ExpiresAt <= s.Now().Unix() {
		s.cancelCLIAuthLocked()
		return nil
	}
	v := a.view
	return &v
}

// Caller holds s.provider.mu.
func (s *Connections) cancelCLIAuthLocked() {
	a := s.State.cliAuth
	if a == nil {
		return
	}
	s.State.cliAuth = nil
	if a.timer != nil {
		a.timer.Stop()
	}
	if a.kill != nil {
		a.kill()
	}
	if a.cancel != nil {
		a.cancel()
	}
}

func (s *Connections) startProviderCLIAuth(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	if c.Ref != "" {
		v, err := s.AIConnection(c.Ref)
		if err != nil || v.Ref != c.Ref || v.Binary != "codex" || v.AuthMethod != "cli" || v.Locked || v.Disabled || v.PlanPaused {
			return AIConnectionView{}, errIdentityUnknown
		}
	}
	runner := s.cliRunner()
	if c.Provider != "openai" || (c.Binary != "" && c.Binary != "codex") {
		return AIConnectionView{}, errors.New("device setup is only enabled for Codex. Other clients require an independent interactive terminal")
	}
	if c.ConfigDir != "" || c.BinaryPath != "" || c.ShadowHome != "" || c.LaunchArgs != "" {
		return AIConnectionView{}, errors.New("sign in to manual CLI installations on the execution host, then check again")
	}
	spec, status, ok := resolveCLIConnectTarget(ctx, runner, c.Provider, c.Binary, "", "")
	if !ok {
		return AIConnectionView{}, errors.New("select a supported CLI subscription provider")
	}
	args := []string{"login", "--device-auth"}
	if status.Problem != "" {
		return AIConnectionView{}, errors.New(status.Problem)
	}
	binPath := status.BinaryPath
	if binPath == "" {
		return AIConnectionView{}, errors.New(spec.Label + " is not installed on this host")
	}

	id, err := auth.RandomToken()
	if err != nil {
		return AIConnectionView{}, err
	}

	s.State.Mu.Lock()
	if cur := s.cliAuthViewLocked(); cur != nil && (cur.State == "starting" || cur.State == "awaiting-code") {
		s.State.Mu.Unlock()
		return AIConnectionView{}, errors.New("finish or cancel the pending CLI sign-in first")
	}
	s.cancelCLIAuthLocked()

	authCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	native, ok := runner.(envCLIRunner)
	if !ok {
		cancel()
		s.State.Mu.Unlock()
		return AIConnectionView{}, errors.New("isolated device login unavailable")
	}
	home, err := os.MkdirTemp(s.Dir, "codex-device-")
	if err != nil {
		cancel()
		s.State.Mu.Unlock()
		return AIConnectionView{}, errors.New("cannot create private Codex home")
	}
	stdout, stderr, waitFn, killFn, startErr := native.StartWithEnv(authCtx, binPath, args, "", []string{"CODEX_HOME=" + home})
	if startErr != nil {
		_ = os.Remove(home)
		cancel()
		s.State.Mu.Unlock()
		return AIConnectionView{}, errors.New("cannot start " + spec.Label + " sign-in")
	}

	attempt := &providerCLIAuthAttempt{home: home,
		view: CLIAuthView{
			Ref:       c.Ref,
			ID:        id,
			Provider:  spec.Provider,
			Binary:    spec.Binary,
			State:     "starting",
			ExpiresAt: s.Now().Add(10 * time.Minute).Unix(),
		},
		cancel: cancel,
		kill:   killFn,
	}
	if c.Ref != "" {
		st := s.CredentialLocked(c.Ref)
		attempt.epoch, attempt.digest = st.Epoch, st.digest
	}
	attempt.timer = time.AfterFunc(10*time.Minute, func() {
		s.State.Mu.Lock()
		if s.State.cliAuth == attempt {
			s.cancelCLIAuthLocked()
		}
		s.State.Mu.Unlock()

	})
	s.State.cliAuth = attempt
	out, viewErr := s.aiConnectionLocked(c.Ref)
	s.State.Mu.Unlock()

	go s.watchProviderCLIAuth(attempt, runner, spec, stdout, stderr, waitFn)
	_ = ctx
	return out, viewErr
}

func (s *Connections) watchProviderCLIAuth(attempt *providerCLIAuthAttempt, runner CLIRunner, spec cliProviderSpec, stdout, stderr io.ReadCloser, waitFn func() error) {
	scanDone := make(chan struct{}, 2)
	scanStream := func(r io.ReadCloser) {
		defer r.Close()

		scanner := bufio.NewScanner(io.LimitReader(r, 256*1024))
		scanner.Buffer(make([]byte, 4096), 64*1024)
		for scanner.Scan() {
			rawLine := scanner.Text()
			vURL, uCode := ParseDeviceAuthLine(rawLine)
			if vURL == "" && uCode == "" {
				continue
			}

			s.State.Mu.Lock()
			if s.State.cliAuth == attempt && (attempt.view.State == "starting" || attempt.view.State == "awaiting-code") {
				if vURL != "" && attempt.view.VerificationURL != vURL {
					attempt.view.VerificationURL = vURL

				}
				if uCode != "" && attempt.view.UserCode != uCode {
					attempt.view.UserCode = uCode

				}
				if attempt.view.State != "awaiting-code" {
					attempt.view.State = "awaiting-code"

				}
			}
			s.State.Mu.Unlock()

		}
		scanDone <- struct{}{}
	}

	if stdout != nil {
		go scanStream(stdout)
	} else {
		scanDone <- struct{}{}
	}
	if stderr != nil {
		go scanStream(stderr)
	} else {
		scanDone <- struct{}{}
	}

	<-scanDone
	<-scanDone
	waitErr := error(nil)
	if waitFn != nil {
		waitErr = waitFn()
	}
	if attempt.timer != nil {
		attempt.timer.Stop()
	}
	if attempt.cancel != nil {
		attempt.cancel()
	}

	if waitErr == nil {
		status := probeSingleCLIWithConfig(context.Background(), runner, spec, "", attempt.home)
		s.State.Mu.Lock()
		if s.State.cliAuth == attempt {
			attempt.view.VerificationURL, attempt.view.UserCode = "", ""
			if status.Authenticated {
				attempt.view.State = "authenticated"
				attempt.view.Message = status.Account
			} else {
				attempt.view.State = "failed"
				attempt.view.Message = "Sign-in finished without active credentials."
			}
		}
		s.State.Mu.Unlock()

		return
	}

	s.State.Mu.Lock()
	if s.State.cliAuth == attempt {
		attempt.view.State = "failed"
		attempt.view.VerificationURL, attempt.view.UserCode = "", ""
		attempt.view.Message = "Device sign-in failed or expired. Start again."
	}
	s.State.Mu.Unlock()

}

func (s *Connections) cancelProviderCLIAuth(c AIConnectionCommand) (AIConnectionView, error) {
	s.State.Mu.Lock()
	a := s.State.cliAuth
	if a == nil || (c.SignInID != "" && a.view.ID != c.SignInID) {
		s.State.Mu.Unlock()
		return AIConnectionView{}, platform.Conflict
	}
	s.cancelCLIAuthLocked()
	s.State.Mu.Unlock()

	return s.AIConnection(c.Ref)
}
