// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"fmt"
	"strings"

	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// LoadSecretValue reads Secret ref.Name in ns and returns data[ref.Key] with surrounding
// whitespace trimmed. Empty ns, ref.Name or ref.Key, a missing Secret, a missing key and a
// value that is empty after trimming are errors. Error text names the namespace, Secret and
// key but never contains the value.
func LoadSecretValue(ctx context.Context, kube kubernetes.Interface, ns string,
	ref cmmeta.SecretKeySelector) (string, error) {
	where := fmt.Sprintf("load secret %s/%s key %q", ns, ref.Name, ref.Key)
	if kube == nil {
		return "", fmt.Errorf("%s: nil kubernetes client", where)
	}
	if ns == "" || ref.Name == "" || ref.Key == "" {
		return "", fmt.Errorf("%s: namespace, secret name and key must not be empty", where)
	}
	sec, err := kube.CoreV1().Secrets(ns).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("%s: %w", where, err)
	}
	raw, ok := sec.Data[ref.Key]
	if !ok {
		return "", fmt.Errorf("%s: key not found", where)
	}
	v := strings.TrimSpace(string(raw))
	if v == "" {
		return "", fmt.Errorf("%s: value is empty", where)
	}
	return v, nil
}
