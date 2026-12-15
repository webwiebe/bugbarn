package writeforward

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/spool"
)

// spooledRequestAt pairs a decoded spooledRequest with the byte offset of the
// end of its line in the spool file, so the caller can advance the cursor
// past exactly the records it successfully forwarded.
type spooledRequestAt struct {
	req       spooledRequest
	endOffset int64
}

// drainBatchRecords bounds how many records one drain pass holds in memory, so
// a backlog of many megabytes is forwarded in steady chunks instead of being
// decoded whole.
const drainBatchRecords = 500

func readRecords(path string, offset int64) ([]spooledRequestAt, int64, error) {
	return readRecordsLimit(path, offset, 0)
}

// readRecordsLimit reads at most limit records after offset (0 reads them all)
// and returns them with the offset after the last line it consumed.
func readRecordsLimit(path string, offset int64, limit int) ([]spooledRequestAt, int64, error) {
	file, offset, err := openSpoolAt(path, offset)
	if err != nil || file == nil {
		return nil, offset, err
	}
	defer func() { _ = file.Close() }()
	var out []spooledRequestAt
	pos := offset
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	scanner.Split(spool.ScanCompleteLines)
	for scanner.Scan() {
		line := scanner.Bytes()
		pos += int64(len(line)) + 1
		if len(line) == 0 {
			continue
		}
		rec, ok := decodeSpooledLine(line, pos)
		if !ok {
			continue
		}
		out = append(out, spooledRequestAt{req: rec, endOffset: pos})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, pos, err
	}
	return out, pos, nil
}

// openSpoolAt opens the spool for reading at offset. A missing file is a nil
// file with no error; an offset past the end starts over at 0.
func openSpoolAt(path string, offset int64) (*os.File, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, offset, nil
		}
		return nil, offset, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, offset, err
	}
	if offset > info.Size() {
		offset = 0
	}
	if _, err := file.Seek(offset, 0); err != nil {
		_ = file.Close()
		return nil, offset, err
	}
	return file, offset, nil
}

// decodeSpooledLine decodes one spool line. A corrupt line (a write torn by a
// crash) is skipped with a warning.
func decodeSpooledLine(line []byte, pos int64) (spooledRequest, bool) {
	var rec spooledRequest
	if err := json.Unmarshal(line, &rec); err != nil {
		slog.Warn("spool: skipping corrupt record", "offset", pos, "error", err)
		return rec, false
	}
	return rec, true
}

type cursorState struct {
	Offset int64 `json:"offset"`
}

func readCursor(dir string) (int64, error) {
	data, err := os.ReadFile(filepath.Join(dir, spoolCursorFileName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	var c cursorState
	if err := json.Unmarshal(data, &c); err != nil {
		return 0, err
	}
	return c.Offset, nil
}

func writeCursor(dir string, offset int64) error {
	data, err := json.Marshal(cursorState{Offset: offset})
	if err != nil {
		return err
	}
	// Write a temp file and rename it into place. os.WriteFile truncates first,
	// so a crash in between left an empty cursor.json that readCursor rejected
	// on every drain pass (BS2-152).
	tmp, err := os.CreateTemp(dir, spoolCursorFileName+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(dir, spoolCursorFileName)); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func resetCursor(dir string) error {
	err := os.Remove(filepath.Join(dir, spoolCursorFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// countRecords counts the records after offset without keeping them, so the
// pending count of a spool that survived a restart starts at what is on disk.
func countRecords(path string, offset int64) (int64, error) {
	file, _, err := openSpoolAt(path, offset)
	if err != nil || file == nil {
		return 0, err
	}
	defer func() { _ = file.Close() }()
	var n int64
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	scanner.Split(spool.ScanCompleteLines)
	for scanner.Scan() {
		if json.Valid(scanner.Bytes()) {
			n++
		}
	}
	return n, scanner.Err()
}
