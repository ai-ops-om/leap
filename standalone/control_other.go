//go:build !darwin && !linux

package standalone

import "errors"

func socketUID(int) (uint32, error) { return 0, errors.New("当前系统不支持本机管理") }
