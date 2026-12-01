// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"strings"
	"testing"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
)

// secretValue is distinctive so a leak into any error string is easy to detect.
const secretValue = "s3cr3t-T0ken-Do-Not-Leak"

type ctxMarker struct{}

// ctxClient records the context that reaches Secrets().Get.
type ctxClient struct {
	*fake.Clientset
	got *context.Context
}

func (c ctxClient) CoreV1() typedcorev1.CoreV1Interface {
	return ctxCore{CoreV1Interface: c.Clientset.CoreV1(), got: c.got}
}

type ctxCore struct {
	typedcorev1.CoreV1Interface
	got *context.Context
}

func (c ctxCore) Secrets(ns string) typedcorev1.SecretInterface {
	return ctxSecrets{SecretInterface: c.CoreV1Interface.Secrets(ns), got: c.got}
}

type ctxSecrets struct {
	typedcorev1.SecretInterface
	got *context.Context
}

func (s ctxSecrets) Get(ctx context.Context, name string, opts metav1.GetOptions) (*corev1.Secret, error) {
	*s.got = ctx
	return s.SecretInterface.Get(ctx, name, opts)
}

func secret(ns, name string, data map[string]string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Data: map[string][]byte{}}
	for k, v := range data {
		s.Data[k] = []byte(v)
	}
	return s
}

func selector(name, key string) cmmeta.SecretKeySelector {
	return cmmeta.SecretKeySelector{LocalObjectReference: cmmeta.LocalObjectReference{Name: name}, Key: key}
}

func TestLoadSecretValue(t *testing.T) {
	t.Parallel()
	stored := []runtime.Object{
		secret("cert-manager", "dns-creds", map[string]string{
			"token":   secretValue + "\n",
			"padded":  " \t" + secretValue + "\r\n",
			"blank":   " \n\t ",
			"empty":   "",
			"another": secretValue,
		}),
		secret("other-ns", "dns-creds", map[string]string{"token": secretValue}),
	}
	tests := []struct {
		name       string
		ns         string
		ref        cmmeta.SecretKeySelector
		want       string
		wantErr    bool
		wantNoCall bool // validation must reject before any API call
	}{
		{name: "trailing newline trimmed", ns: "cert-manager", ref: selector("dns-creds", "token"), want: secretValue},
		{name: "surrounding whitespace trimmed", ns: "cert-manager", ref: selector("dns-creds", "padded"), want: secretValue},
		{name: "empty namespace", ns: "", ref: selector("dns-creds", "token"), wantErr: true, wantNoCall: true},
		{name: "empty secret name", ns: "cert-manager", ref: selector("", "token"), wantErr: true, wantNoCall: true},
		{name: "empty key", ns: "cert-manager", ref: selector("dns-creds", ""), wantErr: true, wantNoCall: true},
		{name: "missing secret", ns: "cert-manager", ref: selector("nope", "token"), wantErr: true},
		{name: "missing secret in namespace", ns: "kube-system", ref: selector("dns-creds", "token"), wantErr: true},
		{name: "missing key", ns: "cert-manager", ref: selector("dns-creds", "absent"), wantErr: true},
		{name: "whitespace-only value", ns: "cert-manager", ref: selector("dns-creds", "blank"), wantErr: true},
		{name: "empty value", ns: "cert-manager", ref: selector("dns-creds", "empty"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fc := fake.NewClientset(stored...)
			var gotCtx context.Context
			ctx := context.WithValue(t.Context(), ctxMarker{}, tt.name)

			got, err := LoadSecretValue(ctx, ctxClient{Clientset: fc, got: &gotCtx}, tt.ns, tt.ref)

			if tt.wantNoCall && len(fc.Actions()) != 0 {
				t.Errorf("API called before validation: %v", fc.Actions())
			}
			if !tt.wantNoCall && (gotCtx == nil || gotCtx.Value(ctxMarker{}) != tt.name) {
				t.Errorf("caller context not passed to Secrets().Get")
			}
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got != tt.want {
					t.Fatalf("got %q, want %q", got, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got value %q", got)
			}
			if got != "" {
				t.Errorf("value %q returned with error", got)
			}
			msg := err.Error()
			if strings.Contains(msg, secretValue) {
				t.Errorf("error leaks secret value: %q", msg)
			}
			for _, part := range []string{tt.ns, tt.ref.Name, tt.ref.Key} {
				if part != "" && !strings.Contains(msg, part) {
					t.Errorf("error %q does not name %q", msg, part)
				}
			}
		})
	}
}

func TestLoadSecretValueNilClient(t *testing.T) {
	t.Parallel()
	var kube kubernetes.Interface
	if _, err := LoadSecretValue(t.Context(), kube, "cert-manager", selector("dns-creds", "token")); err == nil {
		t.Fatal("expected error for nil client")
	}
}
