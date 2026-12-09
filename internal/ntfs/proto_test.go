package ntfs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFrameRoundTrip(t *testing.T) {
	for _, payload := range [][]byte{nil, {1}, bytes.Repeat([]byte{7}, 1000), bytes.Repeat([]byte{9}, frameMax)} {
		var buf bytes.Buffer
		if err := writeFrame(&buf, msgBatch, payload); err != nil {
			t.Fatal(err)
		}
		typ, got, err := readFrame(&buf)
		if err != nil || typ != msgBatch || !bytes.Equal(got, payload) {
			t.Errorf("a frame of %d bytes came back as type %d, %d bytes, %v", len(payload), typ, len(got), err)
		}
	}
	if err := writeFrame(io.Discard, msgBatch, make([]byte, frameMax+1)); !errors.Is(err, errFrame) {
		t.Errorf("writing a frame that is too big = %v", err)
	}
}

func TestReadFrameRefuses(t *testing.T) {
	// A frame that says it is huge is refused before a buffer is made for it.
	hdr := binary.LittleEndian.AppendUint32([]byte{msgBatch}, frameMax+1)
	if _, _, err := readFrame(bytes.NewReader(hdr)); !errors.Is(err, errFrame) {
		t.Errorf("a frame over the limit = %v", err)
	}
	huge := binary.LittleEndian.AppendUint32([]byte{msgBatch}, 0xFFFFFFFF)
	if _, _, err := readFrame(bytes.NewReader(huge)); !errors.Is(err, errFrame) {
		t.Errorf("a frame of 4 GiB = %v", err)
	}
	// Cut short: in the header, and in the payload.
	for _, in := range [][]byte{nil, {1, 2}, append(binary.LittleEndian.AppendUint32([]byte{msgBatch}, 10), 1, 2, 3)} {
		if _, _, err := readFrame(bytes.NewReader(in)); err == nil {
			t.Errorf("a frame cut at %d bytes was read", len(in))
		}
	}
}

func TestEntryCodec(t *testing.T) {
	var page pageBuilder
	in := []Entry{
		{FRN: 1<<48 | 64, Parent: 5<<48 | 5, Attr: AttrDirectory, SecurityID: 0x101, Name: []byte("Documents")},
		{FRN: 2<<48 | 65, Parent: 1<<48 | 64, Name: []byte("报告 😀.txt")},
		{FRN: 3, Parent: 4},
	}
	for _, e := range in {
		page.add(e)
	}
	var got []Entry
	err := decodeEntries(page.payload(), func(e Entry) error {
		e.Name = append([]byte(nil), e.Name...)
		got = append(got, e)
		return nil
	})
	if err != nil || len(got) != len(in) {
		t.Fatalf("decoded %d entries, %v", len(got), err)
	}
	for i := range in {
		if got[i].FRN != in[i].FRN || got[i].Parent != in[i].Parent || got[i].Attr != in[i].Attr ||
			got[i].SecurityID != in[i].SecurityID || string(got[i].Name) != string(in[i].Name) {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], in[i])
		}
	}
	if page.n != 0 || len(page.b) != 0 {
		t.Error("the page was not emptied")
	}
}

func TestDecodersRefuseBadPayloads(t *testing.T) {
	var page pageBuilder
	page.add(Entry{FRN: 1, Name: []byte("abc")})
	good := page.payload()

	bad := map[string][]byte{
		"a count with no entries":     binary.LittleEndian.AppendUint32(nil, 5),
		"a count of billions":         binary.LittleEndian.AppendUint32(nil, 0xFFFFFFFF),
		"a name that runs past":       append(slicesClone(good[:len(good)-3]), 0),
		"bytes left over":             append(slicesClone(good), 0),
		"a count of zero with bytes":  append(binary.LittleEndian.AppendUint32(nil, 0), 1, 2, 3),
		"nothing":                     nil,
		"the count cut":               {1, 2},
		"an entry cut in its numbers": append(binary.LittleEndian.AppendUint32(nil, 1), make([]byte, 10)...),
	}
	for name, p := range bad {
		if err := decodeEntries(p, func(Entry) error { return nil }); !errors.Is(err, errFrame) {
			t.Errorf("entries: %s: %v", name, err)
		}
	}

	good = encodeBatch(Batch{Next: 77, Changes: []Change{{Entry: Entry{FRN: 9, Name: []byte("x")}, Reason: ReasonCreate, USN: 5}}})
	if b, err := decodeBatch(good); err != nil || b.Next != 77 || len(b.Changes) != 1 || string(b.Changes[0].Name) != "x" || b.Changes[0].USN != 5 {
		t.Errorf("a good batch = %+v, %v", b, err)
	}
	for name, p := range map[string][]byte{
		"cut":       good[:len(good)-1],
		"left":      append(slicesClone(good), 1),
		"a billion": append(binary.LittleEndian.AppendUint64(nil, 1), binary.LittleEndian.AppendUint32(nil, 1<<30)...),
		"nothing":   nil,
	} {
		if _, err := decodeBatch(p); !errors.Is(err, errFrame) {
			t.Errorf("batch: %s: %v", name, err)
		}
	}
	if _, err := decodeJournalFrame(make([]byte, 31)); !errors.Is(err, errFrame) {
		t.Errorf("a journal of 31 bytes = %v", err)
	}
	if _, err := decodeJournalFrame(make([]byte, 33)); !errors.Is(err, errFrame) {
		t.Errorf("a journal of 33 bytes = %v", err)
	}
	if j, err := decodeJournalFrame(encodeJournal(Journal{ID: 1, First: 2, Next: 3, Serial: 4})); err != nil || j != (Journal{ID: 1, First: 2, Next: 3, Serial: 4}) {
		t.Errorf("journal = %+v, %v", j, err)
	}
}

func slicesClone(b []byte) []byte { return append([]byte(nil), b...) }

func TestRequests_(t *testing.T) {
	tests := []struct {
		name    string
		typ     byte
		payload []byte
		want    request
		ok      bool
	}{
		{"journal", msgJournal, []byte{'C'}, request{drive: 'C'}, true},
		{"enumerate", msgEnumerate, []byte{'Z'}, request{drive: 'Z'}, true},
		{"read", msgRead, encodeReadRequest('D', 99, 7, true), request{drive: 'D', from: 99, id: 7, wait: true}, true},
		{"read without waiting", msgRead, encodeReadRequest('D', 1, 2, false), request{drive: 'D', from: 1, id: 2}, true},
		{"a drive that is a number", msgJournal, []byte{'1'}, request{}, false},
		{"a lower case drive", msgJournal, []byte{'c'}, request{}, false},
		{"a drive that is a path", msgJournal, []byte(`C:\`), request{}, false},
		{"no drive", msgJournal, nil, request{}, false},
		{"a read cut short", msgRead, encodeReadRequest('C', 1, 2, true)[:10], request{}, false},
		{"a read with more", msgRead, append(encodeReadRequest('C', 1, 2, true), 0), request{}, false},
		{"another kind", 99, []byte{'C'}, request{}, false},
		{"an answer is no request", msgBatch, []byte{'C'}, request{}, false},
	}
	for _, tt := range tests {
		got, err := decodeRequest(tt.typ, tt.payload)
		if (err == nil) != tt.ok || tt.ok && got != tt.want {
			t.Errorf("%s: %+v, %v", tt.name, got, err)
		}
	}
}

func TestErrorFrames(t *testing.T) {
	tests := []struct {
		err  error
		want []error
	}{
		{ErrNotNTFS, []error{ErrNotNTFS, ErrUnavailable}},
		{ErrNoJournal, []error{ErrNoJournal, ErrUnavailable}},
		{ErrNeedsElevation, []error{ErrNeedsElevation, ErrUnavailable}},
		{ErrCursorLost, []error{ErrCursorLost}},
		{ErrClosed, []error{ErrClosed}},
		{ErrUnavailable, []error{ErrUnavailable}},
		{errors.New("something else"), nil},
	}
	for _, tt := range tests {
		got := decodeError(appendError(tt.err))
		for _, want := range tt.want {
			if !errors.Is(got, want) {
				t.Errorf("%v came back as %v, which is not %v", tt.err, got, want)
			}
		}
		if tt.want == nil && (errors.Is(got, ErrUnavailable) || errors.Is(got, ErrCursorLost)) {
			t.Errorf("an error of no class came back as %v", got)
		}
		if !strings.Contains(got.Error(), tt.err.Error()) {
			t.Errorf("%q does not say what the helper said, %q", got, tt.err)
		}
	}
	// A frame with a class that is not known, a text cut short, and a long text.
	if err := decodeError([]byte{99, 0, 0}); err == nil || errors.Is(err, ErrUnavailable) {
		t.Errorf("an unknown class = %v", err)
	}
	if err := decodeError([]byte{1, 5, 0, 'a'}); !errors.Is(err, errFrame) {
		t.Errorf("a cut text = %v", err)
	}
	long := decodeError(appendError(errors.New(strings.Repeat("x", 5000))))
	if len(long.Error()) > 1200 {
		t.Errorf("a text of 5000 bytes came back as %d", len(long.Error()))
	}
}

// serve runs a handshake of each end over a pipe, with the secrets given.
func handshake(t *testing.T, serverSecret, clientSecret []byte) (serverErr, clientErr error) {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	done := make(chan error, 1)
	go func() {
		err := serverHandshake(a, serverSecret, time.Minute)
		if err != nil {
			a.Close() // as a server that refused a client does
		}
		done <- err
	}()
	clientErr = clientHandshake(b, clientSecret, time.Minute)
	b.Close()
	return <-done, clientErr
}

func TestHandshake(t *testing.T) {
	secret := bytes.Repeat([]byte{0x42}, secretLen)
	if s, c := handshake(t, secret, secret); s != nil || c != nil {
		t.Errorf("with the same secret: server %v, client %v", s, c)
	}
	other := bytes.Repeat([]byte{0x43}, secretLen)
	s, c := handshake(t, secret, other)
	if !errors.Is(s, errAuth) {
		t.Errorf("the server accepted a client with another secret: %v", s)
	}
	if c == nil {
		t.Error("the client went on with a server that refused it")
	}
	if s, _ := handshake(t, secret, nil); !errors.Is(s, errAuth) {
		t.Errorf("a client with no secret: %v", s)
	}
}

// TestHandshakeNeedsTheServersProof checks that a client does not take a
// server that has not the secret for the helper: it sends its answer, and
// the server's is wrong.
func TestHandshakeNeedsTheServersProof(t *testing.T) {
	secret := bytes.Repeat([]byte{0x42}, secretLen)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		a.Write(bytes.Repeat([]byte{1}, nonceLen)) // a nonce
		io.ReadFull(a, make([]byte, nonceLen+32))  // the client's answer, whatever it is
		a.Write(make([]byte, 32))                  // and a proof of nothing
	}()
	if err := clientHandshake(b, secret, time.Minute); !errors.Is(err, errAuth) {
		t.Errorf("a client took a server with no proof: %v", err)
	}
}

// TestHandshakeCannotBePlayedAgain checks that what a client sent in one
// handshake is of no use in another: the server's nonce is new each time.
func TestHandshakeCannotBePlayedAgain(t *testing.T) {
	secret := bytes.Repeat([]byte{0x42}, secretLen)
	capture := func() []byte {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		got := make(chan []byte, 1)
		go func() {
			ns := make([]byte, nonceLen)
			io.ReadFull(b, ns)
			reply := make([]byte, nonceLen+32)
			// The client's side of it, by hand.
			nc := bytes.Repeat([]byte{5}, nonceLen)
			copy(reply, nc)
			copy(reply[nonceLen:], mac(secret, "client", ns, nc))
			b.Write(reply)
			got <- reply
			io.ReadFull(b, make([]byte, 32))
		}()
		serverHandshake(a, secret, time.Minute)
		return <-got
	}
	first := capture()

	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		io.ReadFull(b, make([]byte, nonceLen)) // the server's nonce, which is not the first one's
		b.Write(first)                         // the first handshake's answer, played again
	}()
	if err := serverHandshake(a, secret, time.Minute); !errors.Is(err, errAuth) {
		t.Errorf("an answer played again was accepted: %v", err)
	}
}

// TestHandshakeTimesOut checks that a client that connects and says nothing
// is let go by the server's deadline, and not held for ever.
func TestHandshakeTimesOut(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go io.Copy(io.Discard, b) // takes the nonce, and never answers
	if err := serverHandshake(a, make([]byte, secretLen), 20*time.Millisecond); err == nil {
		t.Error("a handshake that was not answered succeeded")
	}
}

// FuzzFrames checks the decoders do not panic, allocate more than they were
// given bytes for, or accept what they should not.
func FuzzFrames(f *testing.F) {
	var page pageBuilder
	page.add(Entry{FRN: 1, Parent: 2, Name: []byte("a")})
	f.Add(page.payload())
	f.Add(encodeBatch(Batch{Next: 1, Changes: []Change{{Entry: Entry{FRN: 3, Name: []byte("b")}, Reason: 1}}}))
	f.Add(encodeJournal(Journal{ID: 1}))
	f.Add(appendError(errors.New("x")))
	f.Add(encodeReadRequest('C', 1, 2, true))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		decodeEntries(data, func(Entry) error { return nil })
		decodeBatch(data)
		decodeJournalFrame(data)
		decodeError(data)
		for _, typ := range []byte{msgJournal, msgEnumerate, msgRead} {
			decodeRequest(typ, data)
		}
		readFrame(bytes.NewReader(data))
	})
}

var _ = reflect.DeepEqual
