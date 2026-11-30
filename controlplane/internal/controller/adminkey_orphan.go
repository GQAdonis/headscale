package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
)

// Recovery of admin keys minted by a reconcile whose Secret write failed
// (final review W-06). Such a key is valid on the instance but stored
// nowhere, so no later reconcile would know to expire it:
//
//  1. it is expired at once, authenticated with itself;
//  2. if that fails, its identifier (the display prefix, never the key) is
//     recorded in annotation admin-key-orphaned on the tenant namespace;
//  3. the next reconcile adds the recorded identifiers to the pending
//     expiries, expires them with the then-current key (or tracks them on
//     Secret headscale-admin like any replaced key) and only then removes
//     them from the namespace.

// orphanedKeyIDs reads annotation admin-key-orphaned from the tenant
// namespace.
func (r *TenantReconciler) orphanedKeyIDs(ctx context.Context, namespace string) ([]string, stageResult) {
	ns := &corev1.Namespace{}

	err := r.APIReader.Get(ctx, client.ObjectKey{Name: namespace}, ns)
	switch {
	case apierrors.IsNotFound(err):
		return nil, succeeded("")
	case err != nil:
		return nil, apiError("get namespace "+namespace, err)
	}

	return splitIDs(ns.Annotations[AnnotationAdminKeyOrphaned]), succeeded("")
}

// discardMintedKey handles a key minted in this reconcile whose Secret
// write failed (writeFailure). It returns writeFailure when the key was
// expired or recorded for expiry, and a combined error when neither worked.
// Neither the key nor anything derived from it beyond its identifier is
// logged or returned.
func (r *TenantReconciler) discardMintedKey(ctx context.Context, namespace, key string, writeFailure stageResult) stageResult {
	log := logf.FromContext(ctx)
	id := apiKeyID(key)

	// The reconcile context may be what made the write fail; the cleanup
	// gets its own bound.
	expireCtx, cancelExpire := context.WithTimeout(context.WithoutCancel(ctx), orphanCleanupTimeout)
	expireErr := r.expireOwnKey(expireCtx, namespace, key, id)

	cancelExpire()

	if expireErr == nil {
		log.Info("expired the admin API key minted by this reconcile because its Secret write failed",
			"namespace", namespace, "secret", AdminKeySecretName, "keyID", id)

		return writeFailure
	}

	// The fallback gets a fresh bound: an expiry that hung until its
	// deadline must not leave the record with an expired context.
	recordCtx, cancelRecord := context.WithTimeout(context.WithoutCancel(ctx), orphanCleanupTimeout)
	recordErr := r.recordOrphanedKeyID(recordCtx, namespace, id)

	cancelRecord()

	if recordErr == nil {
		log.Info("could not expire the admin API key minted by this reconcile after its Secret write failed; "+
			"recorded on the namespace for expiry by the next reconcile",
			"namespace", namespace, "keyID", id, "expireError", expireErr.Error())

		return writeFailure
	}

	err := errors.Join(writeFailure.err, expireErr, recordErr)

	return stageResult{
		reason: tenancyv1alpha1.ReasonAPIError,
		message: fmt.Sprintf("Secret %s/%s write failed after minting admin API key %s; expiring the key failed (%v) "+
			"and recording it on the namespace failed (%v); it stays valid until its expiration: %s",
			namespace, AdminKeySecretName, id, expireErr, recordErr, writeFailure.message),
		err: fmt.Errorf("discard minted admin key %s: %w", id, err),
	}
}

// expireOwnKey expires key (identifier id) authenticated with itself. A key
// the instance does not know counts as expired.
func (r *TenantReconciler) expireOwnKey(ctx context.Context, namespace, key, id string) error {
	if id == "" {
		return errors.New("the minted key has no identifier")
	}

	api, err := r.apiClient(namespace, key)
	if err != nil {
		return err
	}

	err = api.ExpireAPIKey(ctx, id)
	if err == nil || errors.Is(err, headscaleapi.ErrNotFound) {
		return nil
	}

	return fmt.Errorf("expire admin API key %s: %w", id, err)
}

// recordOrphanedKeyID adds id to annotation admin-key-orphaned on the
// tenant namespace with a merge patch, leaving every other label and
// annotation (the tenant identity and Pod Security labels the namespace
// admission policy checks) untouched.
func (r *TenantReconciler) recordOrphanedKeyID(ctx context.Context, namespace, id string) error {
	if id == "" {
		return errors.New("the minted key has no identifier")
	}

	return r.patchOrphanedKeyIDs(ctx, namespace, func(ids []string) []string {
		return unionIDs(ids, []string{id})
	})
}

// forgetOrphanedKeyIDs removes ids from annotation admin-key-orphaned once
// they are expired or tracked on Secret headscale-admin.
func (r *TenantReconciler) forgetOrphanedKeyIDs(ctx context.Context, namespace string, ids []string) stageResult {
	if len(ids) == 0 {
		return succeeded("")
	}

	err := r.patchOrphanedKeyIDs(ctx, namespace, func(current []string) []string {
		return slices.DeleteFunc(current, func(id string) bool { return slices.Contains(ids, id) })
	})
	if err != nil {
		return apiError("clear orphaned admin key identifiers on namespace "+namespace, err)
	}

	return succeeded("")
}

// patchOrphanedKeyIDs rewrites annotation admin-key-orphaned on namespace
// through edit; an empty result removes the annotation.
func (r *TenantReconciler) patchOrphanedKeyIDs(ctx context.Context, namespace string, edit func([]string) []string) error {
	ns := &corev1.Namespace{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Name: namespace}, ns); err != nil {
		return fmt.Errorf("get namespace %s: %w", namespace, err)
	}

	current := splitIDs(ns.Annotations[AnnotationAdminKeyOrphaned])
	want := strings.Join(edit(slices.Clone(current)), ",")

	if want == strings.Join(current, ",") {
		return nil
	}

	updated := ns.DeepCopy()
	updated.Annotations = maps.Clone(ns.Annotations)

	if updated.Annotations == nil {
		updated.Annotations = map[string]string{}
	}

	if want == "" {
		delete(updated.Annotations, AnnotationAdminKeyOrphaned)
	} else {
		updated.Annotations[AnnotationAdminKeyOrphaned] = want
	}

	if err := r.Patch(ctx, updated, client.MergeFrom(ns)); err != nil {
		return fmt.Errorf("patch namespace %s: %w", namespace, err)
	}

	return nil
}
