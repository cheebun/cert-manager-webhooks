// SPDX-License-Identifier: MIT

package alidns

import (
	"bytes"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fqdn = "_acme-challenge.example.com."
	zone = "example.com."
)

func TestSolver_Name(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "alidns", NewSolver().Name())
}

func TestSolver_SetLogLevel(t *testing.T) {
	t.Parallel()
	s := NewSolver()
	require.NoError(t, s.SetLogLevel("debug"))
	require.Error(t, s.SetLogLevel("loud"))
}

// Old: "no existing records calls AddDomainRecord".
func TestSolver_Present_CreatesTXT(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	require.NoError(t, solverFor(t, api).Present(challenge(fqdn, zone, "v")))
	assert.Equal(t, []string{"v"}, api.txtValues("example.com", "_acme-challenge"))
	assert.Equal(t, testKeyID, api.calls("AddDomainRecord")[0].keyID)
}

// Old: "existing record with same value returns nil without Add or Update".
func TestSolver_Present_ExistingValueIsNoop(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "v")
	require.NoError(t, solverFor(t, api).Present(challenge(fqdn, zone, "v")))
	assert.Empty(t, api.calls("AddDomainRecord"))
	assert.Equal(t, []string{"v"}, api.txtValues("example.com", "_acme-challenge"))
}

// Old: "matching record is deleted by ID".
func TestSolver_CleanUp_DeletesMatchingByID(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "v")
	id := api.all()[0].id
	require.NoError(t, solverFor(t, api).CleanUp(challenge(fqdn, zone, "v")))
	dels := api.calls("DeleteDomainRecord")
	require.Len(t, dels, 1)
	assert.Equal(t, id, dels[0].params.Get("RecordId"))
	assert.Empty(t, api.txtValues("example.com", "_acme-challenge"))
}

// Old: "no matching value returns nil without calling Delete" and "no records returns nil".
func TestSolver_CleanUp_NothingToDelete(t *testing.T) {
	t.Parallel()
	for name, seed := range map[string][]string{"other value": {"other"}, "no records": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			api.seedTXT("example.com", "_acme-challenge", seed...)
			require.NoError(t, solverFor(t, api).CleanUp(challenge(fqdn, zone, "v")))
			assert.Empty(t, api.calls("DeleteDomainRecord"))
			assert.Len(t, api.txtValues("example.com", "_acme-challenge"), len(seed))
		})
	}
}

// Old: "DescribeDomainRecords/AddDomainRecord/DeleteDomainRecord error is propagated".
func TestSolver_APIErrorsPropagate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, action string
		present      bool
	}{
		{"present describe", "DescribeDomainRecords", true},
		{"present add", "AddDomainRecord", true},
		{"cleanup describe", "DescribeDomainRecords", false},
		{"cleanup delete", "DeleteDomainRecord", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			api.seedTXT("example.com", "_acme-challenge", "v")
			if tc.present {
				api.seedTXT("example.com", "_acme-challenge", "x") // so Present has to add
			}
			api.fail(tc.action, http.StatusForbidden, "Forbidden.RAM")
			s := solverFor(t, api)
			var err error
			if tc.present {
				err = s.Present(challenge(fqdn, zone, "new"))
			} else {
				err = s.CleanUp(challenge(fqdn, zone, "v"))
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "Forbidden.RAM")
		})
	}
}

// Old client.go: credentials are trimmed, and values with control characters or inner
// blanks are rejected (validSecretData). The error names the field, never the value.
func TestSolver_SecretValidation(t *testing.T) {
	t.Parallel()
	t.Run("surrounding whitespace is trimmed", func(t *testing.T) {
		t.Parallel()
		api := newFakeAPI(t)
		s := solverWithSecret(t, api, map[string][]byte{
			"access-key-id": []byte(" \t" + testKeyID + "\n"), "access-key-secret": []byte(testKeySecret + "\r\n"),
		})
		require.NoError(t, s.Present(challenge(fqdn, zone, "v")))
		assert.Equal(t, testKeyID, api.calls("")[0].keyID)
	})
	for name, data := range map[string]map[string][]byte{
		"control char in id":      {"access-key-id": []byte("LTAI\x01bad"), "access-key-secret": []byte(testKeySecret)},
		"inner space in secret":   {"access-key-id": []byte(testKeyID), "access-key-secret": []byte("se cret")},
		"DEL in secret":           {"access-key-id": []byte(testKeyID), "access-key-secret": []byte("se\x7fcret")},
		"missing secret key":      {"access-key-id": []byte(testKeyID)},
		"empty id after trimming": {"access-key-id": []byte("  "), "access-key-secret": []byte(testKeySecret)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api := newFakeAPI(t)
			err := solverWithSecret(t, api, data).Present(challenge(fqdn, zone, "v"))
			require.Error(t, err)
			for _, v := range data {
				if s := string(bytes.TrimSpace(v)); s != "" {
					assert.NotContains(t, err.Error(), s)
				}
			}
			assert.Empty(t, api.calls(""), "no API call with a rejected credential")
		})
	}
}

func TestSolver_InvalidConfigFailsBeforeAPI(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	err := solverFor(t, api).Present(challengeWith(fqdn, zone, "v", `{}`))
	require.ErrorContains(t, err, "accessKeyIdRef")
	assert.Empty(t, api.calls(""))
}

// Logs carry zone, fqdn and record IDs but never a credential or a TXT value, also on errors.
func TestSolver_LogsNoSecretsOrValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	var buf bytes.Buffer
	s := solverFor(t, api)
	logTo(s, &buf)
	const value = "txt-value-must-not-be-logged"

	require.NoError(t, s.Present(challenge(fqdn, zone, value)))
	require.NoError(t, s.CleanUp(challenge(fqdn, zone, value)))
	api.fail("DescribeDomainRecords", http.StatusForbidden, "Forbidden.RAM")
	err := s.Present(challenge(fqdn, zone, value))

	require.Error(t, err)
	assert.NotContains(t, err.Error(), value)
	out := buf.String()
	assert.Contains(t, out, "_acme-challenge.example.com.")
	assert.Contains(t, out, "req-")
	for _, secret := range []string{testKeySecret, value} {
		assert.NotContains(t, out, secret)
	}
}

// The SDK sends the TXT value in the query string; a transport error (*url.Error) must
// not carry it into the returned error or the logs.
func TestSolver_TransportErrorHidesValue(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.drop("AddDomainRecord", 4)
	var buf bytes.Buffer
	s := solverFor(t, api)
	logTo(s, &buf)
	const value = "txt-value-must-not-leak"

	err := s.Present(challenge(fqdn, zone, value))

	require.Error(t, err)
	assert.Contains(t, err.Error(), `Post "http://`)
	assert.NotContains(t, err.Error(), value)
	assert.NotContains(t, buf.String(), value)
	assert.NotEmpty(t, api.calls("AddDomainRecord"))
}

// Concurrent challenges each build their own SDK client; under -race this guards against
// sharing dara's pooled http.Client, which the SDK mutates on every call.
func TestSolver_ConcurrentChallenges(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	var wg sync.WaitGroup
	for _, v := range []string{"a", "b", "c", "d"} {
		wg.Go(func() { assert.NoError(t, solverFor(t, api).Present(challenge(fqdn, zone, v))) })
	}
	wg.Wait()
	assert.Equal(t, []string{"a", "b", "c", "d"}, api.txtValues("example.com", "_acme-challenge"))
}
