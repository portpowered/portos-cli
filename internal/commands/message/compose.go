package message

import (
	"context"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
)

// Compose returns the message that port message would send for the same command and arguments, for a
// caller that saves it instead of sending it.
func Compose(ctx context.Context, client apiclient.Client, params RunParams) (api.Message, error) {
	request, err := (&MessageCommand{apiClient: client}).buildRequest(ctx, params)
	if err != nil {
		return api.Message{}, err
	}
	return request.Message, nil
}
