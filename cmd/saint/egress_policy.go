package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/montcao/saint/internal/store"
)

func readEgressPolicy(path string) (*store.EgressPolicy, error) {
	if path == "" {
		return nil, nil
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open egress policy: %w", err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > 65536 {
		return nil, fmt.Errorf("egress policy must be a regular file at most 64 KiB")
	}
	return decodeEgressPolicy(f)
}

func decodeEgressPolicy(r io.Reader) (*store.EgressPolicy, error) {
	data, err := io.ReadAll(io.LimitReader(r, 65537))
	if err != nil {
		return nil, err
	}
	if len(data) > 65536 {
		return nil, fmt.Errorf("egress policy exceeds 64 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p store.EgressPolicy
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("invalid egress policy JSON")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, fmt.Errorf("trailing egress policy data")
	}
	snapshot, err := p.Snapshot()
	if err != nil {
		return nil, err
	}
	if snapshot.Unknown != "deny" {
		return nil, fmt.Errorf("session egress ask is not supported yet")
	}
	return snapshot, nil
}
