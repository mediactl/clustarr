/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package postgres

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// An Address answers where a database is, as that stands when it is asked.
// A pool asks for every connection it opens ([OpenAt]), so an address that
// changes under a running process -- a role's password, rotated -- is
// followed without a restart.
type Address interface {
	// Read is the address now.
	Read() (string, error)
	// Changes reports whether a later Read may answer another address. A
	// connection the server refuses waits for an address that changes to
	// change ([Dialer]); one that cannot is refused at once.
	Changes() bool
}

// errNoAddress is an Address with nothing to answer.
var errNoAddress = errors.New("postgres: no address")

// Fixed is dsn, whenever it is asked: an address read once, from a flag or
// the environment, which cannot change while the process runs.
func Fixed(dsn string) Address { return fixed(dsn) }

type fixed string

func (f fixed) Read() (string, error) {
	if f == "" {
		return "", errNoAddress
	}
	return string(f), nil
}

func (fixed) Changes() bool { return false }

// File is the address path holds, read each time it is asked: a Secret's
// key mounted as a file, which the kubelet rewrites when the Secret
// changes (an environment variable is what the Secret held when the
// container started, for as long as the container runs).
//
// otherwise is the address while the file holds none -- it is not there
// yet, or it is empty -- and may be empty itself. A pod's Secret volume
// that is optional is mounted empty when the Secret is made after the pod
// (the manager's, whose own init container makes it), and filled at the
// kubelet's next sync, a minute or so later; the same Secret through the
// environment is read when the container starts. So a process is given
// both, and starts on the second.
//
// No error of File quotes an address: it carries the password.
func File(path, otherwise string) Address { return mounted{path: path, otherwise: otherwise} }

type mounted struct{ path, otherwise string }

func (f mounted) Read() (string, error) {
	b, err := os.ReadFile(f.path)
	if at := strings.TrimSpace(string(b)); err == nil && at != "" {
		return at, nil
	}
	if f.otherwise != "" {
		return f.otherwise, nil
	}
	if err != nil {
		return "", fmt.Errorf("%w: %w", errNoAddress, err)
	}
	return "", fmt.Errorf("%w: %s is empty", errNoAddress, f.path)
}

func (mounted) Changes() bool { return true }

// From is the address a process was given as dsn (a flag, the environment)
// and as the file that holds it: the file's when there is one, read for
// every connection, with dsn standing while the file holds nothing; else
// dsn; and nil with neither.
func From(dsn, file string) Address {
	dsn, file = strings.TrimSpace(dsn), strings.TrimSpace(file)
	switch {
	case file != "":
		return File(file, dsn)
	case dsn != "":
		return Fixed(dsn)
	default:
		return nil
	}
}
