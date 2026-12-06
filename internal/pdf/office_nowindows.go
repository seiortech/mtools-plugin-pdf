//go:build !windows

package pdf

import "context"

func detectMSOfficeApps() []string {
	return nil
}

func convertWithMSOffice(ctx context.Context, inAbs, outPDF string) error {
	return ErrUnsupportedEngine
}

// RunMSOfficeHelper is a no-op on non-Windows platforms.
func RunMSOfficeHelper(_ []string) int {
	return 1
}
