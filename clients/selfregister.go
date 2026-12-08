package clients

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// HTTPDoer is the minimal interface the self-registration client needs
// from net/http; tests inject an *http.Client backed by httptest.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// ErrCredentialsRejected is returned when the configured credentials are
// neither the Armorial built-in super client nor a valid service client.
// Startup must abort with this error; there is deliberately no fallback to
// running business traffic with unverified or super credentials.
var errCredentialUpstream = errors.New("Armorial: upstream unavailable")

var ErrCredentialsRejected = errors.New("clients: credentials rejected")

// Resolution contains verified credentials for this service's runtime requests.
type Resolution struct {
	ClientID     string
	ClientSecret string
	Exchanged    bool
}

// ResolveServiceCredentials probes the Core issuance endpoint. A Super
// Client may create this client's dedicated credential once; an ordinary
// client shall receive 401 and proceed to verify its own credentials.
func ResolveServiceCredentials(rootURL, serviceName, clientID, clientSecret string, doer HTTPDoer, scopes ...string) (*Resolution, error) {
	httpClient := plainHTTPClient(doer)
	rootURL = strings.TrimRight(rootURL, "/")
	issueURL, err := url.JoinPath(rootURL, "/internal/oauth/clients")
	if err != nil {
		return nil, err
	}
	request := struct {
		ClientID     string   `json:"client_id"`
		CredentialID string   `json:"credential_id"`
		Scopes       []string `json:"scopes"`
	}{serviceName, "bootstrap", append([]string{}, scopes...)}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, issueURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Basic "+basicAuth(clientID, clientSecret))
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: credential issuance request failed: %v", errCredentialUpstream, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusCreated:
		var result struct {
			Data struct {
				ClientID     string   `json:"client_id"`
				CredentialID string   `json:"credential_id"`
				ClientSecret string   `json:"client_secret"`
				Scopes       []string `json:"scopes"`
			} `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
			return nil, fmt.Errorf("Armorial: unreadable issuance response; check deployment credentials or rotate %q explicitly", serviceName)
		}
		if result.Data.ClientID != serviceName || result.Data.CredentialID != request.CredentialID ||
			result.Data.ClientSecret == "" || result.Data.ClientSecret == clientSecret ||
			!slices.Equal(result.Data.Scopes, request.Scopes) {
			return nil, errors.New("Armorial: issued credential does not match the requested identity and scopes")
		}
		if err := verifyServiceCredentials(rootURL, result.Data.ClientID, result.Data.ClientSecret, httpClient); err != nil {
			return nil, err
		}
		return &Resolution{ClientID: result.Data.ClientID, ClientSecret: result.Data.ClientSecret, Exchanged: true}, nil
	case http.StatusUnauthorized:
		if err := verifyServiceCredentials(rootURL, clientID, clientSecret, httpClient); err != nil {
			return nil, err
		}
		return &Resolution{ClientID: clientID, ClientSecret: clientSecret}, nil
	case http.StatusConflict:
		return nil, fmt.Errorf("Armorial: client %q already exists; inject its dedicated credentials or rotate explicitly", serviceName)
	case http.StatusBadRequest:
		var result struct{ Code, Message string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result)
		return nil, fmt.Errorf("Armorial: service credential issuance rejected (%s): %s", result.Code, result.Message)
	default:
		if resp.StatusCode >= 500 {
			return nil, fmt.Errorf("%w: credential issuance answered status %d", errCredentialUpstream, resp.StatusCode)
		}
		return nil, fmt.Errorf("Armorial: credential issuance answered status %d", resp.StatusCode)
	}
}

// verifyServiceCredentials performs a plain client_credentials token
// request to prove the configured pair is a usable service client.
func verifyServiceCredentials(rootURL, clientID, clientSecret string, httpClient *http.Client) error {
	tokenURL, err := url.JoinPath(rootURL, "/oauth/token")
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, tokenURL,
		strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Basic "+basicAuth(clientID, clientSecret))

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: token verification request failed: %v", ErrCredentialsRejected, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: not the super client and no valid service client either (token endpoint answered %d)",
			ErrCredentialsRejected, resp.StatusCode)
	}
	return nil
}

// RegisterPresencePlain performs the presence (bonjour) handshake without
// attaching any OAuth2 token. The endpoint itself requires no
// authentication, and the startup credential resolution must not put a
// super-derived token on the wire for anything other than the exchange
// call itself.
func RegisterPresencePlain(rootURL string, req PresenceRequest, doer HTTPDoer) error {
	httpClient := plainHTTPClient(doer)
	u, err := url.JoinPath(strings.TrimRight(rootURL, "/"), "/services/presence")
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(req); err != nil {
		return err
	}
	httpReq, err := http.NewRequest(http.MethodPost, u, &buf)
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("clients: presence registration request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("clients: presence registration returned status %d", resp.StatusCode)
	}
	return nil
}

func basicAuth(clientID, clientSecret string) string {
	return base64.StdEncoding.EncodeToString([]byte(clientID + ":" + clientSecret))
}

func plainHTTPClient(doer HTTPDoer) *http.Client {
	client := http.Client{Timeout: 15 * time.Second}
	if existing, ok := doer.(*http.Client); ok {
		client = *existing
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}
