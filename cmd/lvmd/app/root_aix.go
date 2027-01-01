//go:build aix

package app

import (
	"github.com/topolvm/topolvm/internal/lvmd"
)

// runPlatformStartupChecks refuses device-classes that AIX cannot provide.
var runPlatformStartupChecks = lvmd.ValidateDeviceClassesAIX
