//go:build windows

package pdf

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"github.com/seiortech/mtools-sdk/pluginapi"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	msOfficeCOMEnvMu        sync.Mutex
	windowsUserProfileDirFn = resolveWindowsUserProfileDir
)

const (
	// msoAutomationSecurityForceDisable disables all macros when opening
	// untrusted Office documents via COM automation.
	msoAutomationSecurityForceDisable = 3

	wdExportFormatPDF = 17
	xlTypePDF         = 0
	ppSaveAsPDF       = 32
	ppAlertsNone      = 1
	msoFalse          = 0
	msoTrue           = -1
	oleSFalse         = 1
)

var osExecutableFn = os.Executable

func putProp(disp *ole.IDispatch, name string, params ...any) error {
	v, err := oleutil.PutProperty(disp, name, params...)
	if v != nil {
		_ = v.Clear()
	}
	return err
}

func callMethodDiscard(disp *ole.IDispatch, name string, params ...any) error {
	v, err := oleutil.CallMethod(disp, name, params...)
	if v != nil {
		_ = v.Clear()
	}
	return err
}

func detectMSOfficeApps() []string {
	type probe struct {
		name   string
		progID string
	}
	probes := []probe{
		{name: "Word", progID: `Word.Application\CLSID`},
		{name: "Excel", progID: `Excel.Application\CLSID`},
		{name: "PowerPoint", progID: `PowerPoint.Application\CLSID`},
	}
	var found []string
	for _, p := range probes {
		k, err := registry.OpenKey(registry.CLASSES_ROOT, p.progID, registry.QUERY_VALUE)
		if err == nil {
			_ = k.Close()
			found = append(found, p.name)
		}
	}
	return found
}

// ensureMSOfficeProfileDirs provisions Desktop, Documents, AppData\Local, and
// AppData\Roaming under the active user profile so Office COM automation
// (especially Excel.Workbooks.Open and Word.Documents.Open) works inside an
// isolated sidecar profile.
func ensureMSOfficeProfileDirs() error {
	profileDir := strings.TrimSpace(os.Getenv("USERPROFILE"))
	if profileDir == "" {
		profileDir = strings.TrimSpace(os.Getenv("HOME"))
	}
	if profileDir == "" {
		return nil
	}
	for _, rel := range []string{
		"Desktop",
		"Documents",
		filepath.Join("AppData", "Local"),
		filepath.Join("AppData", "Roaming"),
	} {
		if err := os.MkdirAll(filepath.Join(profileDir, rel), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func resolveWindowsUserProfileDir() (string, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return "", err
	}
	defer tok.Close()
	return tok.GetUserProfileDirectory()
}

func withMSOfficeUserProfileEnv(log *slog.Logger) func() {
	msOfficeCOMEnvMu.Lock()
	orig, hadOrig := os.LookupEnv("USERPROFILE")
	realProfile, err := windowsUserProfileDirFn()
	if err == nil && strings.TrimSpace(realProfile) != "" && !strings.EqualFold(strings.TrimSpace(orig), strings.TrimSpace(realProfile)) {
		if log != nil {
			log.Debug("temporarily restoring Windows USERPROFILE for Office COM")
		}
		_ = os.Setenv("USERPROFILE", realProfile)
	}
	if err := ensureMSOfficeProfileDirs(); err != nil && log != nil {
		log.Warn("failed to prepare Windows Office profile dirs", "err", pluginapi.RedactString(err.Error()))
	}
	return func() {
		if hadOrig {
			_ = os.Setenv("USERPROFILE", orig)
		} else {
			_ = os.Unsetenv("USERPROFILE")
		}
		msOfficeCOMEnvMu.Unlock()
	}
}

func convertWithMSOffice(ctx context.Context, inAbs, outPDF string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ext := strings.ToLower(filepath.Ext(inAbs))
	appName := msOfficeAppForExt(ext)
	if appName == "" {
		return fmt.Errorf("%w: Microsoft Office cannot convert %s", ErrUnsupportedFormat, ext)
	}

	log := pluginapi.LoggerFromContext(ctx).With("component", "office", "engine", "msoffice")
	exePath, exeErr := osExecutableFn()
	if exeErr != nil || strings.TrimSpace(exePath) == "" {
		return runMSOfficeCOMDirect(ctx, inAbs, outPDF, ext, appName, log)
	}

	log.Debug("spawning isolated Microsoft Office COM helper", "app", appName, "file", filepath.Base(inAbs))
	cmd := exec.CommandContext(ctx, exePath, "--internal-msoffice-convert", "-in", inAbs, "-out", outPDF, "-ext", ext)
	prepareCommand(cmd)
	cmd.Env = restrictedSubprocessEnv()
	// Keep stdin open so closing it on cancel lets the helper run Quit() gracefully before WaitDelay kills it.
	stdinPipe, pipeErr := cmd.StdinPipe()
	if pipeErr == nil {
		origCancel := cmd.Cancel
		cmd.Cancel = func() error {
			_ = stdinPipe.Close()
			if origCancel != nil {
				return origCancel()
			}
			return nil
		}
	}
	var out boundedOutputBuffer
	out.limit = 64 * 1024
	cmd.Stdout = &out
	cmd.Stderr = &out

	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(string(out.Bytes()))
		if msg == "" {
			msg = err.Error()
		}
		log.Error("Microsoft Office COM conversion failed", "app", appName, "file", filepath.Base(inAbs), "err", pluginapi.RedactString(msg))
		return fmt.Errorf("%w: %s", ErrConversionFailed, msg)
	}
	return nil
}

// RunMSOfficeHelper executes an isolated MS Office COM conversion inside a dedicated child process.
func RunMSOfficeHelper(args []string) int {
	fs := flag.NewFlagSet("msoffice-helper", flag.ContinueOnError)
	inAbs := fs.String("in", "", "input file")
	outPDF := fs.String("out", "", "output pdf")
	ext := fs.String("ext", "", "extension")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if strings.TrimSpace(*inAbs) == "" || strings.TrimSpace(*outPDF) == "" {
		fmt.Fprintln(os.Stderr, "missing -in or -out")
		return 2
	}
	e := strings.ToLower(strings.TrimSpace(*ext))
	if e == "" {
		e = strings.ToLower(filepath.Ext(*inAbs))
	}
	appName := msOfficeAppForExt(e)
	if appName == "" {
		fmt.Fprintf(os.Stderr, "unsupported format %s\n", e)
		return 1
	}
	helperCtx, helperCancel := context.WithCancel(context.Background())
	defer helperCancel()
	// Watch stdin EOF so parent cancellation triggers graceful COM Quit() before taskkill.
	go func() {
		var buf [1]byte
		_, _ = os.Stdin.Read(buf[:])
		helperCancel()
	}()
	if err := runMSOfficeCOMDirect(helperCtx, *inAbs, *outPDF, e, appName, nil); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	return 0
}

func runMSOfficeCOMDirect(ctx context.Context, inAbs, outPDF, ext, appName string, log *slog.Logger) error {
	restoreEnv := withMSOfficeUserProfileEnv(log)
	if log != nil {
		log.Debug("starting Microsoft Office COM conversion", "app", appName, "file", filepath.Base(inAbs))
	}

	errCh := make(chan error, 1)
	go func() {
		defer restoreEnv()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer func() {
			if r := recover(); r != nil {
				errCh <- fmt.Errorf("%w: COM panic: %v", ErrConversionFailed, r)
			}
		}()

		if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
			oleErr, ok := err.(*ole.OleError)
			if !ok || oleErr.Code() != oleSFalse {
				errCh <- fmt.Errorf("%w: COM init failed: %v", ErrConversionFailed, err)
				return
			}
		}
		defer ole.CoUninitialize()

		var err error
		switch appName {
		case "Word":
			err = convertWithWordCOM(ctx, inAbs, outPDF)
		case "Excel":
			err = convertWithExcelCOM(ctx, inAbs, outPDF)
		case "PowerPoint":
			err = convertWithPowerPointCOM(ctx, inAbs, outPDF)
		default:
			err = fmt.Errorf("%w: %s", ErrUnsupportedFormat, ext)
		}
		errCh <- err
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errCh:
		if err != nil && ctx.Err() == nil && log != nil {
			log.Error("Microsoft Office COM conversion failed", "app", appName, "file", filepath.Base(inAbs), "err", pluginapi.RedactString(err.Error()))
		}
		return err
	}
}

func dispatchFromVariant(v *ole.VARIANT, name string) (*ole.IDispatch, error) {
	if v == nil {
		return nil, fmt.Errorf("%w: %s returned nil VARIANT", ErrConversionFailed, name)
	}
	d := v.ToIDispatch()
	if d == nil {
		_ = v.Clear()
		return nil, fmt.Errorf("%w: %s did not return IDispatch", ErrConversionFailed, name)
	}
	return d, nil
}

func convertWithWordCOM(ctx context.Context, inAbs, outPDF string) error {
	unknown, err := oleutil.CreateObject("Word.Application")
	if err != nil {
		return fmt.Errorf("%w: create Word.Application: %v", ErrConversionFailed, err)
	}
	defer unknown.Release()

	word, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return fmt.Errorf("%w: query Word IDispatch: %v", ErrConversionFailed, err)
	}
	defer word.Release()
	defer func() {
		_ = callMethodDiscard(word, "Quit", false)
	}()

	_ = putProp(word, "Visible", false)
	_ = putProp(word, "DisplayAlerts", 0)
	if err := putProp(word, "AutomationSecurity", msoAutomationSecurityForceDisable); err != nil {
		return fmt.Errorf("%w: Word failed to disable macros: %v", ErrConversionFailed, err)
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	docsVar, err := oleutil.GetProperty(word, "Documents")
	if err != nil {
		return fmt.Errorf("%w: Word Documents collection: %v", ErrConversionFailed, err)
	}
	docs, err := dispatchFromVariant(docsVar, "Word.Documents")
	if err != nil {
		return err
	}
	defer docsVar.Clear()

	// Documents.Open(FileName, ConfirmConversions=false, ReadOnly=true, AddToRecentFiles=false, PasswordDocument="", PasswordTemplate="", Revert=true)
	docVar, err := oleutil.CallMethod(docs, "Open", inAbs, false, true, false, "", "", true)
	if err != nil {
		return fmt.Errorf("%w: Word failed to open document: %v", ErrConversionFailed, err)
	}
	doc, err := dispatchFromVariant(docVar, "Word.Documents.Open")
	if err != nil {
		return err
	}
	defer docVar.Clear()
	defer func() {
		_ = callMethodDiscard(doc, "Close", false)
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := callMethodDiscard(doc, "ExportAsFixedFormat", outPDF, wdExportFormatPDF); err != nil {
		return fmt.Errorf("%w: Word PDF export failed: %v", ErrConversionFailed, err)
	}
	return nil
}

func convertWithExcelCOM(ctx context.Context, inAbs, outPDF string) error {
	unknown, err := oleutil.CreateObject("Excel.Application")
	if err != nil {
		return fmt.Errorf("%w: create Excel.Application: %v", ErrConversionFailed, err)
	}
	defer unknown.Release()

	excel, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return fmt.Errorf("%w: query Excel IDispatch: %v", ErrConversionFailed, err)
	}
	defer excel.Release()
	defer func() {
		_ = callMethodDiscard(excel, "Quit")
	}()

	_ = putProp(excel, "Visible", false)
	_ = putProp(excel, "DisplayAlerts", false)
	if err := putProp(excel, "AutomationSecurity", msoAutomationSecurityForceDisable); err != nil {
		return fmt.Errorf("%w: Excel failed to disable macros: %v", ErrConversionFailed, err)
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	workbooksVar, err := oleutil.GetProperty(excel, "Workbooks")
	if err != nil {
		return fmt.Errorf("%w: Excel Workbooks collection: %v", ErrConversionFailed, err)
	}
	workbooks, err := dispatchFromVariant(workbooksVar, "Excel.Workbooks")
	if err != nil {
		return err
	}
	defer workbooksVar.Clear()

	// Workbooks.Open(Filename, UpdateLinks=0, ReadOnly=true, Format=nil, Password="", WriteResPassword="")
	wbVar, err := oleutil.CallMethod(workbooks, "Open", inAbs, 0, true, nil, "", "")
	if err != nil {
		return fmt.Errorf("%w: Excel failed to open workbook: %v", ErrConversionFailed, err)
	}
	wb, err := dispatchFromVariant(wbVar, "Excel.Workbooks.Open")
	if err != nil {
		return err
	}
	defer wbVar.Clear()
	defer func() {
		_ = callMethodDiscard(wb, "Close", false)
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := callMethodDiscard(wb, "ExportAsFixedFormat", xlTypePDF, outPDF); err != nil {
		return fmt.Errorf("%w: Excel PDF export failed: %v", ErrConversionFailed, err)
	}
	return nil
}

func convertWithPowerPointCOM(ctx context.Context, inAbs, outPDF string) error {
	unknown, err := oleutil.CreateObject("PowerPoint.Application")
	if err != nil {
		return fmt.Errorf("%w: create PowerPoint.Application: %v", ErrConversionFailed, err)
	}
	defer unknown.Release()

	ppt, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return fmt.Errorf("%w: query PowerPoint IDispatch: %v", ErrConversionFailed, err)
	}
	defer ppt.Release()
	defer func() {
		_ = callMethodDiscard(ppt, "Quit")
	}()

	_ = putProp(ppt, "DisplayAlerts", ppAlertsNone)
	if err := putProp(ppt, "AutomationSecurity", msoAutomationSecurityForceDisable); err != nil {
		return fmt.Errorf("%w: PowerPoint failed to disable macros: %v", ErrConversionFailed, err)
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	presVar, err := oleutil.GetProperty(ppt, "Presentations")
	if err != nil {
		return fmt.Errorf("%w: PowerPoint Presentations collection: %v", ErrConversionFailed, err)
	}
	presentations, err := dispatchFromVariant(presVar, "PowerPoint.Presentations")
	if err != nil {
		return err
	}
	defer presVar.Clear()

	// Presentations.Open(FileName, ReadOnly=msoTrue, Untitled=msoFalse, WithWindow=msoFalse)
	docVar, err := oleutil.CallMethod(presentations, "Open", inAbs, msoTrue, msoFalse, msoFalse)
	if err != nil {
		return fmt.Errorf("%w: PowerPoint failed to open presentation: %v", ErrConversionFailed, err)
	}
	doc, err := dispatchFromVariant(docVar, "PowerPoint.Presentations.Open")
	if err != nil {
		return err
	}
	defer docVar.Clear()
	defer func() {
		_ = callMethodDiscard(doc, "Close")
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := callMethodDiscard(doc, "SaveAs", outPDF, ppSaveAsPDF); err != nil {
		return fmt.Errorf("%w: PowerPoint PDF export failed: %v", ErrConversionFailed, err)
	}
	return nil
}
