package subscriptions

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/portpowered/portos-cli/internal/commands/events"
)

// ChooseEvent asks which event to watch and returns its name. It offers only what the endpoint advertises.
func (c *Command) ChooseEvent(ctx context.Context, ref string, in io.Reader, out io.Writer) (string, error) {
	id, _, err := c.owned(ctx, ref, "endpoints")
	if err != nil {
		return "", err
	}
	endpoint, err := c.watch().Endpoint(ctx, id)
	if err != nil {
		return "", err
	}
	offered := events.Offered(endpoint)
	switch len(offered) {
	case 0:
		return "", c.watch().Unoffered(endpoint, "")
	case 1:
		return confirmEvent(offered[0], in, out)
	default:
		return pickEvent(offered, in, out)
	}
}

var errCanceled = errors.New("subscription canceled")

func answer(prompt string, in io.Reader, out io.Writer) (string, error) {
	if _, err := io.WriteString(out, prompt); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	return strings.ToLower(strings.TrimSpace(line)), err
}

func confirmEvent(e events.Event, in io.Reader, out io.Writer) (string, error) {
	reply, err := answer(fmt.Sprintf("Subscribe to %s (version %s)? [y/N] ", e.Name, e.Version), in, out)
	if err != nil {
		return "", err
	}
	if reply == "y" || reply == "yes" {
		return e.Name, nil
	}
	return "", errCanceled
}

func pickEvent(offered []events.Event, in io.Reader, out io.Writer) (string, error) {
	var prompt strings.Builder
	prompt.WriteString("This endpoint offers:\n")
	for i, e := range offered {
		fmt.Fprintf(&prompt, "  %d. %s\n", i+1, e.Name)
	}
	fmt.Fprintf(&prompt, "Which one? [1-%d, Enter cancels] ", len(offered))
	reply, err := answer(prompt.String(), in, out)
	if err != nil {
		return "", err
	}
	for i, e := range offered {
		if reply == strconv.Itoa(i+1) || reply == e.Name {
			return e.Name, nil
		}
	}
	return "", errCanceled
}
