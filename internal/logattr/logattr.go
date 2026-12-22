// Package logattr names the attributes that log lines share.
package logattr

import "log/slog"

func Error(err error) slog.Attr { return slog.Any("error", err) }
