package redis

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
)

const (
	maxLine  = 4096
	maxBulk  = 2 << 20
	maxReply = 4 << 20
	maxTotal = 8 << 20
	maxArray = 8192
	maxNodes = 16384
	maxDepth = 8
)

type reply struct {
	kind    byte
	null    bool
	data    []byte
	integer int64
	items   []reply
}

func (r reply) is(kind byte) bool { return r.kind == kind && !r.null }
func (r reply) ok() bool          { return r.is('+') && string(r.data) == "OK" }

func writeRequest(w io.Writer, args [][]byte) error {
	frame := appendLength(nil, '*', len(args))
	for _, a := range args {
		frame = appendLength(frame, '$', len(a))
		frame = append(frame, a...)
		frame = append(frame, '\r', '\n')
	}
	for len(frame) != 0 {
		n, err := w.Write(frame)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(frame) {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}

func appendLength(out []byte, marker byte, n int) []byte {
	out = append(out, marker)
	out = strconv.AppendInt(out, int64(n), 10)
	return append(out, '\r', '\n')
}

type frameReader struct {
	in                          *bufio.Reader
	limit, used, nodes, pending int
	lineBuffer                  [maxLine]byte
}

func readReply(in *bufio.Reader, op operation, remaining int) (reply, *errorReply, int, error) {
	return readReplyPart(in, op, remaining, true)
}

func readReplyPart(in *bufio.Reader, op operation, remaining int, last bool) (reply, *errorReply, int, error) {
	r := frameReader{in: in, limit: min(maxReply, remaining), nodes: 1, pending: 1}
	v, rejected, err := r.node(1, op)
	if err == nil && last && in.Buffered() != 0 {
		err = failure("protocol")
	}
	return v, rejected, r.used, err
}

func (r *frameReader) node(depth int, op operation) (reply, *errorReply, error) {
	r.pending--
	line, err := r.line()
	if err != nil {
		return reply{}, nil, err
	}
	v := reply{kind: line[0]}
	body := line[1:]
	switch v.kind {
	case '+':
		v.data = bytes.Clone(body)
	case '-':
		if depth != 1 || len(body) == 0 {
			return reply{}, nil, failure("protocol")
		}
		e := classifyReply(op, body)
		return reply{}, &e, nil
	case ':':
		n, ok := respNumber(body, true)
		if !ok {
			return reply{}, nil, failure("protocol")
		}
		v.integer = n
	case '$', '*':
		n, ok := respNumber(body, false)
		if !ok || n < -1 || (body[0] == '-' && string(body) != "-1") {
			return reply{}, nil, failure("protocol")
		}
		if n == -1 {
			v.null = true
			break
		}
		if v.kind == '$' {
			if n > maxBulk || n+2+int64(r.pending)*3 > int64(r.limit-r.used) {
				return reply{}, nil, failure("limit")
			}
			if v.data, err = r.bulk(int(n)); err != nil {
				return reply{}, nil, err
			}
			break
		}
		if n > maxArray || n > int64(maxNodes-r.nodes) || (n > 0 && depth == maxDepth) ||
			(n+int64(r.pending))*3 > int64(r.limit-r.used) {
			return reply{}, nil, failure("limit")
		}
		r.nodes += int(n)
		r.pending += int(n)
		v.items = make([]reply, int(n))
		for i := range v.items {
			child, _, err := r.node(depth+1, op)
			if err != nil {
				return reply{}, nil, err
			}
			v.items[i] = child
		}
	default:
		return reply{}, nil, failure("protocol")
	}
	return v, nil, nil
}

func (r *frameReader) line() ([]byte, error) {
	remaining := r.limit - r.used
	if remaining < 3 {
		return nil, failure("limit")
	}
	var line []byte
	var err error
	if remaining >= maxLine {
		line, err = r.in.ReadSlice('\n')
	} else {
		line, err = r.budgetedLine(remaining)
	}
	r.used += len(line)
	if len(line) > maxLine || errors.Is(err, bufio.ErrBufferFull) {
		return nil, failure("limit")
	}
	if err != nil {
		return nil, r.readError(err)
	}
	n := len(line)
	if n < 3 || line[n-2] != '\r' || bytes.IndexByte(line[:n-2], '\r') >= 0 {
		return nil, failure("protocol")
	}
	return line[:n-2], nil
}

func (r *frameReader) budgetedLine(remaining int) ([]byte, error) {
	for i := range remaining {
		b, err := r.in.ReadByte()
		if err != nil {
			return r.lineBuffer[:i], err
		}
		r.lineBuffer[i] = b
		if b == '\n' {
			return r.lineBuffer[:i+1], nil
		}
	}
	return r.lineBuffer[:remaining], bufio.ErrBufferFull
}

func (r *frameReader) bulk(size int) ([]byte, error) {
	data := make([]byte, size)
	if err := r.readFull(data); err != nil {
		return nil, err
	}
	var trailer [2]byte
	if err := r.readFull(trailer[:]); err != nil {
		return nil, err
	}
	if trailer != [2]byte{'\r', '\n'} {
		return nil, failure("protocol")
	}
	return data, nil
}

func (r *frameReader) readFull(b []byte) error {
	n, err := io.ReadFull(r.in, b)
	r.used += n
	return r.readError(err)
}

func (r *frameReader) readError(err error) error {
	if r.used != 0 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
		return failure("protocol")
	}
	return err
}

func respNumber(data []byte, plus bool) (int64, bool) {
	if len(data) == 0 {
		return 0, false
	}
	digits := data
	if data[0] == '-' || (plus && data[0] == '+') {
		digits = data[1:]
	}
	if len(digits) == 0 {
		return 0, false
	}
	for _, b := range digits {
		if b < '0' || b > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(string(data), 10, 64)
	return n, err == nil
}
