//go:build leap_local

package gateway

import "errors"

func (*App) openRemote() error { return errors.New("gateway: this build supports local storage only") }
