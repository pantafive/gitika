package hookmailbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

// SendPrompt marks the session busy and waits for the application's answer, so the mark lands before Claude Code
// sends the prompt to the model.
func SendPrompt(conn net.Conn, started time.Time, timeout time.Duration) error {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("setting the prompt deadline: %w", err)
	}
	if err := json.NewEncoder(conn).Encode(Message{Type: TypePrompt, Started: started}); err != nil {
		return fmt.Errorf("sending the prompt mark: %w", err)
	}
	var answer Message
	if err := json.NewDecoder(conn).Decode(&answer); err != nil {
		return fmt.Errorf("reading the prompt answer: %w", err)
	}
	if answer.Type != TypeOK {
		return fmt.Errorf("unexpected prompt answer %q", answer.Type)
	}
	return nil
}

// SendCodexPrompt marks a Codex session busy and takes the events of the turn the prompt starts, if any,
// acknowledging them before it returns.
func SendCodexPrompt(conn net.Conn, started time.Time, timeout time.Duration) (Message, error) {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return Message{}, fmt.Errorf("setting the prompt deadline: %w", err)
	}
	encoder, decoder := json.NewEncoder(conn), json.NewDecoder(conn)
	if err := encoder.Encode(Message{Type: TypePrompt, Started: started, Codex: true}); err != nil {
		return Message{}, fmt.Errorf("sending the prompt mark: %w", err)
	}
	var answer Message
	if err := decoder.Decode(&answer); err != nil {
		return Message{}, fmt.Errorf("reading the prompt answer: %w", err)
	}
	switch answer.Type {
	case TypeOK:
		return Message{}, nil
	case TypeContext:
	default:
		return Message{}, fmt.Errorf("unexpected prompt answer %q", answer.Type)
	}
	if err := encoder.Encode(Message{Type: TypeAck, Batch: answer.Batch}); err != nil {
		return Message{}, fmt.Errorf("acknowledging the events: %w", err)
	}
	var acked Message
	if err := decoder.Decode(&acked); err != nil {
		return Message{}, fmt.Errorf("reading the acknowledgement: %w", err)
	}
	if acked.Type != TypeAcked {
		return Message{}, fmt.Errorf("unexpected acknowledgement answer %q", acked.Type)
	}
	return answer, nil
}

// SendCodexStop marks a Codex session idle; the application, not the hook, waits for its events.
func SendCodexStop(conn net.Conn, started time.Time, timeout time.Duration) error {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("setting the stop deadline: %w", err)
	}
	if err := json.NewEncoder(conn).Encode(Message{Type: TypeStop, Started: started, Codex: true}); err != nil {
		return fmt.Errorf("sending the stop mark: %w", err)
	}
	var answer Message
	if err := json.NewDecoder(conn).Decode(&answer); err != nil {
		return fmt.Errorf("reading the stop answer: %w", err)
	}
	if answer.Type != TypeDone {
		return fmt.Errorf("unexpected stop answer %q", answer.Type)
	}
	return nil
}

// StopHook is the Stop hook's side of the protocol: a claim, then the application's lines.
type StopHook struct {
	conn    net.Conn
	decoder *json.Decoder
}

func ClaimStop(conn net.Conn, started time.Time) (*StopHook, error) {
	if err := conn.SetWriteDeadline(time.Now().Add(claimDeadline)); err != nil {
		return nil, fmt.Errorf("setting the claim deadline: %w", err)
	}
	if err := json.NewEncoder(conn).Encode(Message{Type: TypeStop, Started: started}); err != nil {
		return nil, fmt.Errorf("claiming the session mailbox: %w", err)
	}
	return &StopHook{conn: conn, decoder: json.NewDecoder(conn)}, nil
}

// Next waits for the application's next line, which may take hours while the session is idle.
func (h *StopHook) Next() (Message, error) {
	var message Message
	if err := h.decoder.Decode(&message); err != nil {
		return Message{}, err
	}
	if message.Type == "" {
		return Message{}, errors.New("a mailbox line without a type")
	}
	return message, nil
}

// Ack confirms the hook is about to deliver batch; only an acked answer allows waking the session.
func (h *StopHook) Ack(batch uint64) error {
	if err := h.conn.SetWriteDeadline(time.Now().Add(writeDeadline)); err != nil {
		return fmt.Errorf("setting the acknowledgement deadline: %w", err)
	}
	if err := json.NewEncoder(h.conn).Encode(Message{Type: TypeAck, Batch: batch}); err != nil {
		return fmt.Errorf("acknowledging the batch: %w", err)
	}
	return nil
}
