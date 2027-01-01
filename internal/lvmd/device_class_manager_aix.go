//go:build aix

package lvmd

import (
	"context"
	"fmt"

	"github.com/topolvm/topolvm/internal/lvmd/command"
	lvmdTypes "github.com/topolvm/topolvm/pkg/lvmd/types"
)

// ValidateDeviceClassesAIX supplements ValidateDeviceClasses: it refuses thin
// device-classes, which AIX LVM cannot provide, and volume groups of an
// unsuitable type.
func ValidateDeviceClassesAIX(ctx context.Context, deviceClasses []*lvmdTypes.DeviceClass) error {
	for _, dc := range deviceClasses {
		if dc.Type == lvmdTypes.TypeThin {
			return fmt.Errorf("device-class %q: thin provisioning is not supported on AIX", dc.Name)
		}
		if err := command.CheckVolumeGroupType(ctx, dc.VolumeGroup); err != nil {
			return fmt.Errorf("device-class %q, volume group %q: %w", dc.Name, dc.VolumeGroup, err)
		}
	}
	return nil
}
