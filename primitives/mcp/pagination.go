package mcp

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const cursorPrefix = "rawgo-mcp-v1:"

func encodeCursor(offset int) string {
	raw := cursorPrefix + strconv.Itoa(offset)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string, total int) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, errors.New("invalid pagination cursor encoding")
	}
	s := string(decoded)
	if !strings.HasPrefix(s, cursorPrefix) {
		return 0, errors.New("unrecognized pagination cursor format")
	}
	offset, err := strconv.Atoi(strings.TrimPrefix(s, cursorPrefix))
	if err != nil || offset < 0 || offset > total {
		return 0, fmt.Errorf("pagination cursor out of bounds")
	}
	return offset, nil
}

func paginateSlice[T any](items []T, cursor string, pageSize int) ([]T, string, error) {
	offset, err := decodeCursor(cursor, len(items))
	if err != nil {
		return nil, "", err
	}
	if offset >= len(items) {
		return []T{}, "", nil
	}
	if pageSize <= 0 || offset+pageSize >= len(items) {
		page := make([]T, len(items)-offset)
		copy(page, items[offset:])
		return page, "", nil
	}
	end := offset + pageSize
	page := make([]T, pageSize)
	copy(page, items[offset:end])
	return page, encodeCursor(end), nil
}
