package pen

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"

	v1alpha1 "github.com/caktus/pipen/operator/api/v1alpha1"
	"github.com/caktus/pipen/operator/internal/config"
)

const (
	devNS   = "tobias"
	penName = "smoke"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := v1beta1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func testConfig() config.Config {
	return config.Config{
		Image:            "ghcr.io/caktus/pipen:latest",
		DiskSize:         "10Gi",
		CPU:              "4",
		Memory:           "8Gi",
		EphemeralStorage: "20Gi",
		NodeSelector:     map[string]string{"openebs.io/engine": "mayastor"},
		StorageClass:     "mayastor-2",
		ServiceAnnotations: map[string]string{
			"tailscale.com/expose": "true",
		},
		TailnetDomain:     "ts.example.net",
		ImagePullPolicy:   "IfNotPresent",
		LoadBalancerClass: "tailscale",
		RuntimeClass:      "",
	}
}

func ownedNS(t *testing.T, name string) *corev1.Namespace {
	t.Helper()
	return &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{"pipen.dev/owner": name},
		},
	}
}

func newClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(testScheme(t)).
		WithObjects(objs...).
		WithStatusSubresource(&v1alpha1.Pen{}).
		Build()
}

func newPen() *v1alpha1.Pen {
	return &v1alpha1.Pen{
		ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS, Generation: 1},
		Spec:       v1alpha1.PenSpec{},
	}
}

func getPen(t *testing.T, c client.Client) *v1alpha1.Pen {
	t.Helper()
	p := &v1alpha1.Pen{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, p); err != nil {
		t.Fatalf("get pen: %v", err)
	}
	return p
}

func devObjects(ns string) []client.Object {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "pipen-dev-" + ns, Namespace: ns},
		Data:       map[string]string{"models.json": "{}", "settings.json": "{}", "litellm_key": "sk-1"},
	}
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "pipen-dev-" + ns, Namespace: ns},
		Data:       map[string][]byte{"authorized_keys": []byte("ssh-ed25519 AAAA")},
	}
	return []client.Object{cm, sec}
}

func readyPod() *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "env-" + penName, Namespace: devNS},
		Spec:       corev1.PodSpec{NodeName: "storage-1"},
	}
	p.Status.Phase = corev1.PodRunning
	p.Status.ContainerStatuses = []corev1.ContainerStatus{{Ready: true}}
	return p
}

func svcWithIngress(hostname, ip string) *corev1.Service {
	s := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS},
	}
	if hostname != "" {
		s.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{Hostname: hostname}}
	} else {
		s.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: ip}}
	}
	return s
}

func reconcileOnce(t *testing.T, c client.Client) reconcile.Result {
	return reconcileOnceIn(t, c, devNS)
}

func reconcileOnceIn(t *testing.T, c client.Client, ns string) reconcile.Result {
	t.Helper()
	return reconcileOnceWith(t, c, ns, testConfig())
}

func reconcileOnceWith(t *testing.T, c client.Client, ns string, cfg config.Config) reconcile.Result {
	t.Helper()
	return reconcileOnceAt(t, c, ns, cfg, time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC))
}

func reconcileOnceAt(t *testing.T, c client.Client, ns string, cfg config.Config, now time.Time) reconcile.Result {
	t.Helper()
	r := &Reconciler{Client: c, Reader: c, Scheme: testScheme(t), Config: cfg, Now: func() time.Time { return now }}
	res, err := r.Reconcile(context.Background(),
		reconcile.Request{NamespacedName: types.NamespacedName{Name: penName, Namespace: ns}})
	if err != nil {
		t.Fatalf("Reconcile error: %v", err)
	}
	return res
}

func TestUnprovisionedNamespaceFails(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: devNS}}
	c := newClient(t, ns, newPen())
	res := reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed", p.Status.Phase)
	}
	if !strings.Contains(p.Status.Message, "namespace not provisioned") {
		t.Errorf("message = %q, want 'namespace not provisioned'", p.Status.Message)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("RequeueAfter = %v, want 0 (permanent failure)", res.RequeueAfter)
	}
	// A failed pen still records the resolved image.
	if p.Status.Image != testConfig().Image {
		t.Errorf("status.image = %q, want %q", p.Status.Image, testConfig().Image)
	}
}

// A present-but-empty pipen.dev/owner label is not provisioned: the guest
// user would be empty and the entrypoint would crash on ${DEV_USER:?}, so
// the pen fails and no pod is created.
func TestEmptyOwnerLabelFails(t *testing.T) {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: devNS, Labels: map[string]string{ownerLabelKey: ""}},
	}
	c := newClient(t, ns, newPen())
	res := reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed", p.Status.Phase)
	}
	if !strings.Contains(p.Status.Message, "empty pipen.dev/owner label") {
		t.Errorf("message = %q, want 'empty pipen.dev/owner label'", p.Status.Message)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("RequeueAfter = %v, want 0 (permanent failure)", res.RequeueAfter)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, &corev1.Pod{}); err == nil {
		t.Error("pod created, want none")
	}
}

func TestMissingDevConfigMapPends(t *testing.T) {
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "pipen-dev-" + devNS, Namespace: devNS},
	}
	c := newClient(t, ownedNS(t, devNS), newPen(), sec)
	res := reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhasePending {
		t.Errorf("phase = %q, want Pending", p.Status.Phase)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected requeue while pending")
	}
}

func TestMissingDevSecretPends(t *testing.T) {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "pipen-dev-" + devNS, Namespace: devNS},
	}
	c := newClient(t, ownedNS(t, devNS), newPen(), cm)
	res := reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhasePending {
		t.Errorf("phase = %q, want Pending", p.Status.Phase)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected requeue while pending")
	}
}

func TestReconcileCreatesObjects(t *testing.T) {
	objs := append([]client.Object{ownedNS(t, devNS), newPen()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	res := reconcileOnce(t, c)
	ctx := context.Background()

	pvc := &corev1.PersistentVolumeClaim{}
	if err := c.Get(ctx, types.NamespacedName{Name: penName + "-persist", Namespace: devNS}, pvc); err != nil {
		t.Fatalf("pvc not created: %v", err)
	}
	if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != "mayastor-2" {
		t.Errorf("pvc storageClass = %v, want mayastor-2", pvc.Spec.StorageClassName)
	}
	if pvc.Spec.VolumeMode == nil || *pvc.Spec.VolumeMode != corev1.PersistentVolumeBlock {
		t.Errorf("pvc volumeMode = %v, want Block", pvc.Spec.VolumeMode)
	}
	if pvc.Spec.Resources.Requests.Storage().String() != "10Gi" {
		t.Errorf("pvc size = %s, want 10Gi", pvc.Spec.Resources.Requests.Storage())
	}
	if pvc.Labels["pipen.dev/env"] != penName {
		t.Errorf("pvc label pipen.dev/env = %q, want %s", pvc.Labels["pipen.dev/env"], penName)
	}

	svc := &corev1.Service{}
	if err := c.Get(ctx, types.NamespacedName{Name: penName, Namespace: devNS}, svc); err != nil {
		t.Fatalf("service not created: %v", err)
	}
	if svc.Spec.Type != corev1.ServiceTypeLoadBalancer {
		t.Errorf("service type = %q, want LoadBalancer", svc.Spec.Type)
	}
	if svc.Spec.LoadBalancerClass == nil || *svc.Spec.LoadBalancerClass != "tailscale" {
		t.Errorf("service LB class = %v, want tailscale", svc.Spec.LoadBalancerClass)
	}
	if svc.Spec.Ports[0].Port != 22 || svc.Spec.Ports[0].Name != "ssh" {
		t.Errorf("service port = %+v, want ssh/22", svc.Spec.Ports[0])
	}
	if svc.Spec.Selector["pipen.dev/env"] != penName {
		t.Errorf("service selector = %v, want pipen.dev/env=%s", svc.Spec.Selector, penName)
	}
	if svc.Annotations["tailscale.com/expose"] != "true" {
		t.Errorf("service annotations = %v, want tailscale.com/expose=true", svc.Annotations)
	}
	if svc.Annotations["tailscale.com/hostname"] != penName {
		t.Errorf("service hostname annotation = %q, want %q (set per pen by the operator)",
			svc.Annotations["tailscale.com/hostname"], penName)
	}
	if len(svc.OwnerReferences) != 1 || svc.OwnerReferences[0].Kind != "Pen" {
		t.Errorf("service ownerRefs = %+v, want one Pen ownerRef", svc.OwnerReferences)
	}

	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(ctx, types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatalf("sandbox not created: %v", err)
	}
	if sandbox.Spec.PodTemplate.Spec.RuntimeClassName != nil {
		t.Errorf("sandbox podTemplate runtimeClass = %v, want nil for empty runtime class", sandbox.Spec.PodTemplate.Spec.RuntimeClassName)
	}
	sec := sandbox.Spec.PodTemplate.Spec.Containers[0].SecurityContext
	if sec == nil || sec.Privileged == nil || !*sec.Privileged {
		t.Error("sandbox container not privileged")
	}
	if sandbox.Spec.PodTemplate.Spec.NodeSelector["openebs.io/engine"] != "mayastor" {
		t.Errorf("sandbox nodeSelector = %v, want openebs.io/engine=mayastor", sandbox.Spec.PodTemplate.Spec.NodeSelector)
	}
	ctr := sandbox.Spec.PodTemplate.Spec.Containers[0]
	if ctr.Image != "ghcr.io/caktus/pipen:latest" {
		t.Errorf("sandbox image = %q, want cfg default", ctr.Image)
	}
	if ctr.ImagePullPolicy != corev1.PullAlways {
		t.Errorf("sandbox pullPolicy = %q, want Always for latest tag", ctr.ImagePullPolicy)
	}
	if ctr.Resources.Requests.Cpu().String() != "4" || ctr.Resources.Limits.Cpu().String() != "4" {
		t.Errorf("sandbox cpu req/lim wrong: %+v", ctr.Resources)
	}
	if ctr.Resources.Requests.Memory().String() != "8Gi" || ctr.Resources.Limits.Memory().String() != "8Gi" {
		t.Errorf("sandbox memory req/lim wrong: %+v", ctr.Resources)
	}
	envs := map[string]string{}
	for _, e := range ctr.Env {
		envs[e.Name] = e.Value
	}
	if envs["DEV_USER"] != devNS {
		t.Errorf("DEV_USER = %q, want %q", envs["DEV_USER"], devNS)
	}
	mounts := map[string]string{}
	for _, m := range ctr.VolumeMounts {
		mounts[m.Name] = m.MountPath
	}
	devices := map[string]string{}
	for _, d := range ctr.VolumeDevices {
		devices[d.Name] = d.DevicePath
	}
	if devices["persist"] != "/dev/persist" || mounts["dev-secret"] != "/run/pipen/secret" || mounts["dev-config"] != "/run/pipen/config" {
		t.Errorf("volumeMounts = %v, volumeDevices = %v", mounts, devices)
	}
	vols := map[string]bool{}
	for _, v := range sandbox.Spec.PodTemplate.Spec.Volumes {
		vols[v.Name] = true
	}
	if !vols["persist"] || !vols["dev-secret"] || !vols["dev-config"] {
		t.Errorf("volumes = %v", vols)
	}
	if len(sandbox.OwnerReferences) != 1 || sandbox.OwnerReferences[0].Kind != "Pen" {
		t.Errorf("sandbox ownerRefs = %+v, want one Pen ownerRef", sandbox.OwnerReferences)
	}
	if sandbox.Labels["pipen.dev/env"] != penName {
		t.Errorf("sandbox label pipen.dev/env = %q", sandbox.Labels["pipen.dev/env"])
	}

	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseCreating {
		t.Errorf("phase = %q, want Creating (sandbox not ready yet)", p.Status.Phase)
	}
	if p.Status.Ready {
		t.Error("ready = true, want false")
	}
	if res.RequeueAfter == 0 {
		t.Error("expected requeue while creating")
	}
}

func optedInNS(t *testing.T, name string) *corev1.Namespace {
	t.Helper()
	ns := ownedNS(t, name)
	ns.Labels["pipen.dev/serviceaccount"] = "true"
	return ns
}

func TestOptInCreatesPerPenServiceAccount(t *testing.T) {
	c := newClient(t, append([]client.Object{optedInNS(t, devNS), newPen()}, devObjects(devNS)...)...)
	reconcileOnce(t, c)

	sa := &corev1.ServiceAccount{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, sa); err != nil {
		t.Fatalf("expected ServiceAccount %s, got: %v", penName, err)
	}
	role := &rbacv1.Role{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, role); err != nil {
		t.Fatalf("expected Role %s, got: %v", penName, err)
	}
	rb := &rbacv1.RoleBinding{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, rb); err != nil {
		t.Fatalf("expected RoleBinding %s, got: %v", penName, err)
	}

	wantRules := []rbacv1.PolicyRule{{
		APIGroups:     []string{""},
		Resources:     []string{"serviceaccounts/token"},
		Verbs:         []string{"create"},
		ResourceNames: []string{penName},
	}}
	if !reflect.DeepEqual(role.Rules, wantRules) {
		t.Errorf("role rules = %v, want %v", role.Rules, wantRules)
	}
	if rb.RoleRef.Kind != "Role" || rb.RoleRef.Name != penName || rb.RoleRef.APIGroup != "rbac.authorization.k8s.io" {
		t.Errorf("roleRef = %+v, want Role/%s", rb.RoleRef, penName)
	}
	wantSubjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: penName, Namespace: devNS}}
	if !reflect.DeepEqual(rb.Subjects, wantSubjects) {
		t.Errorf("subjects = %v, want %v", rb.Subjects, wantSubjects)
	}
	for _, obj := range []client.Object{sa, role, rb} {
		ref := metav1.GetControllerOf(obj)
		if ref == nil || ref.Kind != "Pen" || ref.Name != penName {
			t.Errorf("%s controller ref = %+v, want Pen %s", obj.GetName(), ref, penName)
		}
	}

	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: podName(penName), Namespace: devNS}, sandbox); err != nil {
		t.Fatalf("get sandbox: %v", err)
	}
	ps := sandbox.Spec.PodTemplate.Spec
	if ps.ServiceAccountName != penName {
		t.Errorf("serviceAccountName = %q, want %q", ps.ServiceAccountName, penName)
	}
	if ps.AutomountServiceAccountToken == nil || !*ps.AutomountServiceAccountToken {
		t.Errorf("automountServiceAccountToken = %v, want true", ps.AutomountServiceAccountToken)
	}
}

func TestOptInRefusesCredentialsAnnotation(t *testing.T) {
	pen := newPen()
	pen.Annotations = map[string]string{credentialsAnnotation: "gh-broker-" + devNS}
	c := newClient(t, append([]client.Object{optedInNS(t, devNS), pen}, devObjects(devNS)...)...)
	reconcileOnce(t, c)

	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Fatalf("phase = %q, want Failed", p.Status.Phase)
	}
	if !strings.Contains(p.Status.Message, credentialsAnnotation) {
		t.Errorf("message = %q, want it to name the %s annotation", p.Status.Message, credentialsAnnotation)
	}
	if !strings.Contains(p.Status.Message, "ServiceAccount") {
		t.Errorf("message = %q, want it to name the opt-in", p.Status.Message)
	}
	// The refusal happens before any identity object is created.
	for _, probe := range []client.Object{&corev1.ServiceAccount{}, &rbacv1.Role{}, &rbacv1.RoleBinding{}} {
		err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, probe)
		if !apierrors.IsNotFound(err) {
			t.Errorf("%s: got %v, want not found", probe.GetName(), err)
		}
	}
}

func TestOptOutConvergesIdentityAway(t *testing.T) {
	auto := true
	sandbox := sandboxWithTTL("8h", nil)
	sandbox.Spec.PodTemplate.Spec.ServiceAccountName = penName
	sandbox.Spec.PodTemplate.Spec.AutomountServiceAccountToken = &auto
	sandbox.Spec.PodTemplate.Spec.Volumes = append(sandbox.Spec.PodTemplate.Spec.Volumes, corev1.Volume{
		Name: "persist",
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: penName + "-persist"},
		},
	})
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: penName + "-persist", Namespace: devNS},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	pen := newPen()
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	rb := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	for _, obj := range []client.Object{sa, role, rb} {
		penOwned(t, pen, obj)
	}
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox, pvc, sa, role, rb}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)

	// The identity objects are deleted.
	for _, probe := range []client.Object{&corev1.ServiceAccount{}, &rbacv1.Role{}, &rbacv1.RoleBinding{}} {
		err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, probe)
		if !apierrors.IsNotFound(err) {
			t.Errorf("%T: got %v, want not found", probe, err)
		}
	}
	// The pod template reverts to no SA and no token.
	got := getSandbox(t, c)
	if got.Spec.PodTemplate.Spec.ServiceAccountName != "" {
		t.Errorf("serviceAccountName = %q, want empty", got.Spec.PodTemplate.Spec.ServiceAccountName)
	}
	if got.Spec.PodTemplate.Spec.AutomountServiceAccountToken == nil || *got.Spec.PodTemplate.Spec.AutomountServiceAccountToken {
		t.Errorf("automountServiceAccountToken = %v, want false", got.Spec.PodTemplate.Spec.AutomountServiceAccountToken)
	}
	// The unpaused pen is moved to Suspended, so the sandbox controller
	// rolls the pod off the old token.
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended", got.Spec.OperatingMode)
	}
}

// penOwned marks obj as controlled by the pen, the way the operator
// owner-references the objects it creates.
func penOwned(t *testing.T, pen *v1alpha1.Pen, obj client.Object) {
	t.Helper()
	if err := controllerutil.SetControllerReference(pen, obj, testScheme(t)); err != nil {
		t.Fatal(err)
	}
}

// An opted-in namespace that already holds a ServiceAccount, Role, or
// RoleBinding named after the pen but not owned by it must fail the pen
// and leave the object alone. Attaching the pen pod to a foreign object
// would hand the pod an identity it was never granted.
func TestOptInCollisionWithUnownedIdentityFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		obj  client.Object
	}{
		{name: "serviceaccount", obj: &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}},
		{name: "role", obj: &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}},
		{name: "rolebinding", obj: &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			key := types.NamespacedName{Name: penName, Namespace: devNS}
			objs := append([]client.Object{optedInNS(t, devNS), newPen(), tc.obj}, devObjects(devNS)...)
			c := newClient(t, objs...)
			stored := tc.obj.DeepCopyObject().(client.Object)
			if err := c.Get(ctx, key, stored); err != nil {
				t.Fatalf("get %s: %v", tc.name, err)
			}
			reconcileOnce(t, c)
			p := getPen(t, c)
			if p.Status.Phase != v1alpha1.PhaseFailed {
				t.Fatalf("phase = %q, want Failed", p.Status.Phase)
			}
			if !strings.Contains(p.Status.Message, "already exists and is not owned by pen") {
				t.Errorf("message = %q, want the ownership refusal", p.Status.Message)
			}
			after := tc.obj.DeepCopyObject().(client.Object)
			if err := c.Get(ctx, key, after); err != nil {
				t.Fatalf("get %s after reconcile: %v", tc.name, err)
			}
			if after.GetResourceVersion() != stored.GetResourceVersion() {
				t.Errorf("%s modified: resourceVersion %q, want %q", tc.name, after.GetResourceVersion(), stored.GetResourceVersion())
			}
			if metav1.GetControllerOf(after) != nil {
				t.Errorf("%s gained an owner reference, want none", tc.name)
			}
		})
	}
}

// An opt-out pass must not touch identity objects named after the pen
// that the Pen does not own: the namespace may carry a foreign
// ServiceAccount or RBAC the dev created, and the sandbox still
// converges away from the SA reference.
func TestOptOutLeavesUnownedIdentityAlone(t *testing.T) {
	auto := true
	sandbox := sandboxWithTTL("8h", nil)
	sandbox.Spec.PodTemplate.Spec.ServiceAccountName = penName
	sandbox.Spec.PodTemplate.Spec.AutomountServiceAccountToken = &auto
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	rb := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	objs := append([]client.Object{ownedNS(t, devNS), newPen(), sandbox, sa, role, rb}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase == v1alpha1.PhaseFailed {
		t.Fatalf("phase = Failed: %s", p.Status.Message)
	}
	// The sandbox converges away from the SA even though the foreign
	// identity objects stay.
	got := getSandbox(t, c)
	if got.Spec.PodTemplate.Spec.ServiceAccountName != "" {
		t.Errorf("serviceAccountName = %q, want empty", got.Spec.PodTemplate.Spec.ServiceAccountName)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended", got.Spec.OperatingMode)
	}
	// The unowned objects survive the opt-out pass.
	for _, probe := range []client.Object{&corev1.ServiceAccount{}, &rbacv1.Role{}, &rbacv1.RoleBinding{}} {
		err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, probe)
		if apierrors.IsNotFound(err) {
			t.Errorf("%T deleted, want left alone", probe)
		}
	}
}

// A namespace that never opted in and holds no sandbox with an SA
// reference must see no identity request at all: its operator Role may
// grant no read or delete (dev-namespace 0.8.2 and older), and a delete
// attempt would 403 and fail every Ready pen on the operator upgrade.
func TestUnoptedInNamespaceWithoutSAAppearsNoIdentityRequests(t *testing.T) {
	identityDeletes := 0
	builder := fake.NewClientBuilder().
		WithScheme(testScheme(t)).
		WithObjects(append([]client.Object{ownedNS(t, devNS), newPen()}, devObjects(devNS)...)...).
		WithStatusSubresource(&v1alpha1.Pen{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				switch obj.(type) {
				case *corev1.ServiceAccount, *rbacv1.Role, *rbacv1.RoleBinding:
					identityDeletes++
					return fmt.Errorf("identity delete attempted: %T", obj)
				}
				return c.Delete(ctx, obj, opts...)
			},
		})
	c := builder.Build()
	reconcileOnce(t, c)
	if identityDeletes != 0 {
		t.Errorf("identity delete attempts = %d, want 0", identityDeletes)
	}
	p := getPen(t, c)
	if p.Status.Phase == v1alpha1.PhaseFailed {
		t.Errorf("phase = Failed: %s, want no failure on a never-opted-in namespace", p.Status.Message)
	}
	// The pen still converges: the sandbox is created without an SA.
	got := getSandbox(t, c)
	if got.Spec.PodTemplate.Spec.ServiceAccountName != "" {
		t.Errorf("serviceAccountName = %q, want empty", got.Spec.PodTemplate.Spec.ServiceAccountName)
	}
}

// A namespace that opts in while a pen is running converges the stored
// pod template onto the per-pen SA and moves the unpaused pen to
// Suspended, so the sandbox controller rolls the pod onto the token.
func TestOptInConvergesRunningSandbox(t *testing.T) {
	// The stored template predates the opt-in: no SA, no token.
	sandbox := sandboxWithTTL("8h", nil)
	objs := append([]client.Object{optedInNS(t, devNS), newPen(), sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase == v1alpha1.PhaseFailed {
		t.Fatalf("phase = Failed: %s", p.Status.Message)
	}
	got := getSandbox(t, c)
	ps := got.Spec.PodTemplate.Spec
	if ps.ServiceAccountName != penName {
		t.Errorf("serviceAccountName = %q, want %q", ps.ServiceAccountName, penName)
	}
	if ps.AutomountServiceAccountToken == nil || !*ps.AutomountServiceAccountToken {
		t.Errorf("automountServiceAccountToken = %v, want true", ps.AutomountServiceAccountToken)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended (the pod rolls onto the token)", got.Spec.OperatingMode)
	}
	sa := &corev1.ServiceAccount{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, sa); err != nil {
		t.Fatalf("get serviceaccount: %v", err)
	}
	if ref := metav1.GetControllerOf(sa); ref == nil || ref.Kind != "Pen" {
		t.Errorf("serviceaccount controller ref = %+v, want Pen", ref)
	}
}

// A paused pen that already converged onto the per-pen SA reconciles as
// a no-op: the sandbox stays Suspended and no spec is written, and the
// identity objects are left alone.
func TestOptInPausedPenConvergesWithoutChurn(t *testing.T) {
	auto := true
	pen := newPen()
	pen.Spec.Paused = true
	sandbox := sandboxWithTTL("", nil)
	sandbox.Spec.OperatingMode = v1beta1.SandboxOperatingModeSuspended
	sandbox.Spec.PodTemplate.Spec.ServiceAccountName = penName
	sandbox.Spec.PodTemplate.Spec.AutomountServiceAccountToken = &auto
	sandbox.Status.Conditions = []metav1.Condition{{
		Type:   string(v1beta1.SandboxConditionSuspended),
		Status: metav1.ConditionTrue,
		Reason: v1beta1.SandboxReasonSuspendedPodTerminated,
	}}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	rb := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	for _, obj := range []client.Object{sa, role, rb} {
		penOwned(t, pen, obj)
	}
	objs := append([]client.Object{optedInNS(t, devNS), pen, sandbox, sa, role, rb}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	got := getSandbox(t, c)
	if got.ResourceVersion != sandbox.ResourceVersion {
		t.Errorf("sandbox updated: resourceVersion %q, want %q (a paused pen gets no churn)", got.ResourceVersion, sandbox.ResourceVersion)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended", got.Spec.OperatingMode)
	}
	for _, probe := range []client.Object{&corev1.ServiceAccount{}, &rbacv1.Role{}, &rbacv1.RoleBinding{}} {
		if err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, probe); err != nil {
			t.Errorf("get %T: %v, want the identity object still present", probe, err)
		}
	}
}

// A second reconcile of a converged opted-in sandbox is a no-op: the
// sandbox spec is untouched (no repeated suspend, no resourceVersion
// bump) and the identity objects are left alone.
func TestOptInSecondReconcileIsNoOp(t *testing.T) {
	auto := true
	sandbox := sandboxWithTTL("", nil)
	sandbox.Spec.PodTemplate.Spec.ServiceAccountName = penName
	sandbox.Spec.PodTemplate.Spec.AutomountServiceAccountToken = &auto
	pen := newPen()
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	rb := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: devNS}}
	for _, obj := range []client.Object{sa, role, rb} {
		penOwned(t, pen, obj)
	}
	objs := append([]client.Object{optedInNS(t, devNS), pen, sandbox, sa, role, rb}, devObjects(devNS)...)
	c := newClient(t, objs...)
	before := getSandbox(t, c)
	reconcileOnce(t, c)
	got := getSandbox(t, c)
	if got.ResourceVersion != before.ResourceVersion {
		t.Errorf("first reconcile updated the converged sandbox: resourceVersion %q, want %q", got.ResourceVersion, before.ResourceVersion)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running (no repeated suspend)", got.Spec.OperatingMode)
	}
	reconcileOnce(t, c)
	got = getSandbox(t, c)
	if got.ResourceVersion != before.ResourceVersion {
		t.Errorf("second reconcile updated the sandbox: resourceVersion %q, want %q", got.ResourceVersion, before.ResourceVersion)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running", got.Spec.OperatingMode)
	}
	for _, probe := range []client.Object{&corev1.ServiceAccount{}, &rbacv1.Role{}, &rbacv1.RoleBinding{}} {
		if err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, probe); err != nil {
			t.Errorf("get %T: %v, want the identity object still present", probe, err)
		}
	}
}

func TestServiceAccountLabelFalseIsOff(t *testing.T) {
	ns := ownedNS(t, devNS)
	ns.Labels["pipen.dev/serviceaccount"] = "false"
	c := newClient(t, append([]client.Object{ns, newPen()}, devObjects(devNS)...)...)
	reconcileOnce(t, c)

	if err := c.Get(context.Background(), types.NamespacedName{Name: penName, Namespace: devNS}, &corev1.ServiceAccount{}); !apierrors.IsNotFound(err) {
		t.Errorf("serviceaccount: got %v, want not found", err)
	}
	ps := getSandbox(t, c).Spec.PodTemplate.Spec
	if ps.ServiceAccountName != "" {
		t.Errorf("serviceAccountName = %q, want empty", ps.ServiceAccountName)
	}
	if ps.AutomountServiceAccountToken == nil || *ps.AutomountServiceAccountToken {
		t.Errorf("automountServiceAccountToken = %v, want false", ps.AutomountServiceAccountToken)
	}
}

// The dev ConfigMap keys are optional (a pen whose ConfigMap carries none
// of them still boots), so the dev-config volume mounts as optional. The
// pen pod runs no cluster-credentialed client, so it mounts no
// ServiceAccount token.
func TestDevConfigVolumeOptionalAndNoSAToken(t *testing.T) {
	objs := append([]client.Object{ownedNS(t, devNS), newPen()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatal(err)
	}
	if sandbox.Spec.PodTemplate.Spec.AutomountServiceAccountToken == nil || *sandbox.Spec.PodTemplate.Spec.AutomountServiceAccountToken {
		t.Errorf("automountServiceAccountToken = %v, want false", sandbox.Spec.PodTemplate.Spec.AutomountServiceAccountToken)
	}
	var cm *corev1.ConfigMapVolumeSource
	for _, v := range sandbox.Spec.PodTemplate.Spec.Volumes {
		if v.Name == "dev-config" {
			cm = v.ConfigMap
		}
	}
	if cm == nil {
		t.Fatal("dev-config volume missing")
	}
	if cm.Optional == nil || !*cm.Optional {
		t.Errorf("dev-config volume optional = %v, want true", cm.Optional)
	}
}

// An empty runtimeClass (the kind e2e cluster shape) must leave the pod
// with no runtime class: kind nodes run no kata runtime.
func TestReconcileNoRuntimeClass(t *testing.T) {
	cfg := testConfig()
	cfg.RuntimeClass = ""
	objs := append([]client.Object{ownedNS(t, devNS), newPen()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatal(err)
	}
	if sandbox.Spec.PodTemplate.Spec.RuntimeClassName != nil {
		t.Errorf("sandbox runtimeClass = %q, want none", *sandbox.Spec.PodTemplate.Spec.RuntimeClassName)
	}
}

// A non-default runtime class must be used as configured: the old code
// hardcoded kata, so only a non-default value proves the config is read.
func TestReconcileCustomRuntimeClass(t *testing.T) {
	cfg := testConfig()
	cfg.RuntimeClass = "gvisor"
	objs := append([]client.Object{ownedNS(t, devNS), newPen()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatal(err)
	}
	if sandbox.Spec.PodTemplate.Spec.RuntimeClassName == nil || *sandbox.Spec.PodTemplate.Spec.RuntimeClassName != "gvisor" {
		t.Errorf("sandbox runtimeClass = %v, want gvisor", sandbox.Spec.PodTemplate.Spec.RuntimeClassName)
	}
}

func TestReconcileReady(t *testing.T) {
	objs := append([]client.Object{
		ownedNS(t, devNS), newPen(), readySandbox(), svcWithIngress("tobias-smoke.ts.example.net", ""),
	}, devObjects(devNS)...)
	c := newClient(t, objs...)
	res := reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseReady || !p.Status.Ready {
		t.Errorf("phase = %q ready = %v, want Ready/true", p.Status.Phase, p.Status.Ready)
	}
	if p.Status.Hostname != "tobias-smoke.ts.example.net" {
		t.Errorf("hostname = %q, want ingress hostname", p.Status.Hostname)
	}
	if p.Status.Node != "storage-1" {
		t.Errorf("node = %q, want storage-1", p.Status.Node)
	}
	if p.Status.ObservedGeneration == 0 {
		t.Error("observedGeneration not set")
	}
	if res.RequeueAfter != requeueReady {
		t.Errorf("RequeueAfter = %v, want %v (periodic refresh keeps status truthful and self-heals)",
			res.RequeueAfter, requeueReady)
	}
}

// A pen with no spec image records the config default in
// status.image, the same reference the operator puts in the pod spec.
func TestStatusRecordsDefaultImage(t *testing.T) {
	objs := append([]client.Object{
		ownedNS(t, devNS), newPen(), readySandbox(), svcWithIngress("tobias-smoke.ts.example.net", ""),
	}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Image != testConfig().Image {
		t.Errorf("status.image = %q, want the config default %q", p.Status.Image, testConfig().Image)
	}
}

// A pen with a spec image records its own image in status.image, not
// the config default.
func TestStatusRecordsOverrideImage(t *testing.T) {
	pen := newPen()
	pen.Spec.Image = "example.com/mine:v1"
	objs := append([]client.Object{
		ownedNS(t, devNS), pen, readySandbox(), svcWithIngress("tobias-smoke.ts.example.net", ""),
	}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Image != "example.com/mine:v1" {
		t.Errorf("status.image = %q, want the spec override example.com/mine:v1", p.Status.Image)
	}
}

// A pen created before the image recording carries a status without the
// field, or with an old value. Its next reconcile records the resolved
// image, the same way the status rewrite tests assert the other fields.
func TestExistingPenRecordsImageOnNextReconcile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		image string // the stored status.image before the reconcile
	}{
		{name: "status without the field", image: ""},
		{name: "status with an old value", image: "old/image:oldtag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pen := newPen()
			pen.Status = v1alpha1.PenStatus{
				ObservedGeneration: 1,
				Phase:              v1alpha1.PhaseReady,
				Ready:              true,
				Hostname:           "tobias-smoke.ts.example.net",
				Image:              tc.image,
			}
			objs := append([]client.Object{
				ownedNS(t, devNS), pen, readySandbox(), svcWithIngress("tobias-smoke.ts.example.net", ""),
			}, devObjects(devNS)...)
			c := newClient(t, objs...)
			reconcileOnce(t, c)
			p := getPen(t, c)
			if p.Status.Image != testConfig().Image {
				t.Errorf("status.image = %q, want the resolved default %q", p.Status.Image, testConfig().Image)
			}
		})
	}
}

func TestReconcileIPFallback(t *testing.T) {
	objs := append([]client.Object{
		ownedNS(t, devNS), newPen(), readySandbox(), svcWithIngress("", "100.64.0.9"),
	}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Hostname != "100.64.0.9" {
		t.Errorf("hostname = %q, want ingress ip fallback", p.Status.Hostname)
	}
	if p.Status.Phase != v1alpha1.PhaseReady {
		t.Errorf("phase = %q, want Ready", p.Status.Phase)
	}
}

// The dev-namespace chart names the namespace <namespacePrefix><dev>
// (default "env-<dev>"). The operator derives every object name from the
// Pen's namespace; the pipen.dev/owner label keeps the bare dev identity.
func TestReconcilePrefixedNamespace(t *testing.T) {
	ns := "env-" + devNS
	owned := ownedNS(t, ns)
	owned.Labels[ownerLabelKey] = devNS
	pen := &v1alpha1.Pen{
		ObjectMeta: metav1.ObjectMeta{Name: penName, Namespace: ns, Generation: 1},
		Spec:       v1alpha1.PenSpec{},
	}
	objs := append([]client.Object{owned, pen}, devObjects(ns)...)
	c := newClient(t, objs...)
	res := reconcileOnceIn(t, c, ns)
	ctx := context.Background()

	pvc := &corev1.PersistentVolumeClaim{}
	if err := c.Get(ctx, types.NamespacedName{Name: penName + "-persist", Namespace: ns}, pvc); err != nil {
		t.Fatalf("pvc not created in %s: %v", ns, err)
	}
	svc := &corev1.Service{}
	if err := c.Get(ctx, types.NamespacedName{Name: penName, Namespace: ns}, svc); err != nil {
		t.Fatalf("service not created in %s: %v", ns, err)
	}
	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(ctx, types.NamespacedName{Name: "env-" + penName, Namespace: ns}, sandbox); err != nil {
		t.Fatalf("sandbox not created in %s: %v", ns, err)
	}

	envs := map[string]string{}
	for _, e := range sandbox.Spec.PodTemplate.Spec.Containers[0].Env {
		envs[e.Name] = e.Value
	}
	if envs["DEV_USER"] != devNS {
		t.Errorf("DEV_USER = %q, want the label value %q (not the namespace name %q)", envs["DEV_USER"], devNS, ns)
	}
	secVol := ""
	cmVol := ""
	for _, v := range sandbox.Spec.PodTemplate.Spec.Volumes {
		if v.Secret != nil {
			secVol = v.Secret.SecretName
		}
		if v.ConfigMap != nil {
			cmVol = v.ConfigMap.Name
		}
	}
	if secVol != "pipen-dev-"+ns {
		t.Errorf("dev-secret volume = %q, want pipen-dev-%s", secVol, ns)
	}
	if cmVol != "pipen-dev-"+ns {
		t.Errorf("dev-config volume = %q, want pipen-dev-%s", cmVol, ns)
	}

	p := &v1alpha1.Pen{}
	if err := c.Get(ctx, types.NamespacedName{Name: penName, Namespace: ns}, p); err != nil {
		t.Fatalf("get pen: %v", err)
	}
	if p.Status.Phase != v1alpha1.PhaseCreating {
		t.Errorf("phase = %q, want Creating (sandbox not ready yet)", p.Status.Phase)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected requeue while creating")
	}
}

func TestReconcileDoesNotMutateExistingPod(t *testing.T) {
	changed := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "env-" + penName, Namespace: devNS},
		Spec: corev1.PodSpec{
			RuntimeClassName: strPtr("kata"),
			Containers: []corev1.Container{{
				Name:  "env",
				Image: "old/image:oldtag",
			}},
		},
	}
	objs := append([]client.Object{
		ownedNS(t, devNS), newPen(), changed, svcWithIngress("", ""),
	}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	pod := &corev1.Pod{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, pod); err != nil {
		t.Fatal(err)
	}
	if pod.Spec.Containers[0].Image != "old/image:oldtag" {
		t.Errorf("pod image mutated to %q, want unchanged", pod.Spec.Containers[0].Image)
	}
}

func TestReconcileCreateErrorFails(t *testing.T) {
	builder := fake.NewClientBuilder().
		WithScheme(testScheme(t)).
		WithObjects(append([]client.Object{ownedNS(t, devNS), newPen()}, devObjects(devNS)...)...).
		WithStatusSubresource(&v1alpha1.Pen{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*v1beta1.Sandbox); ok {
					return fmt.Errorf("forbidden: no sandbox create in this test")
				}
				return c.Create(ctx, obj, opts...)
			},
		})
	c := builder.Build()
	res := reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed", p.Status.Phase)
	}
	if p.Status.Message == "" {
		t.Error("Failed pen has no message")
	}
	if res.RequeueAfter != 0 {
		t.Errorf("RequeueAfter = %v, want 0 on failure", res.RequeueAfter)
	}
}

func TestReconcileInvalidQuantityFails(t *testing.T) {
	pen := newPen()
	pen.Spec = v1alpha1.PenSpec{CPU: "bogus"}
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed for invalid quantity", p.Status.Phase)
	}
	if p.Status.Message == "" {
		t.Error("Failed pen has no message")
	}
}

func TestReconcileSpecDefaultsAndOverride(t *testing.T) {
	pen := newPen()
	pen.Spec = v1alpha1.PenSpec{CPU: "8", Memory: "16Gi", DiskSize: "20Gi"}
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatal(err)
	}
	ctr := sandbox.Spec.PodTemplate.Spec.Containers[0]
	if ctr.Resources.Requests.Cpu().String() != "8" {
		t.Errorf("cpu = %s, want spec override 8", ctr.Resources.Requests.Cpu())
	}
	if ctr.Resources.Requests.Memory().String() != "16Gi" {
		t.Errorf("memory = %s, want spec override 16Gi", ctr.Resources.Requests.Memory())
	}
	pvc := &corev1.PersistentVolumeClaim{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-persist", Namespace: devNS}, pvc); err != nil {
		t.Fatal(err)
	}
	if pvc.Spec.Resources.Requests.Storage().String() != "20Gi" {
		t.Errorf("pvc size = %s, want spec override 20Gi", pvc.Spec.Resources.Requests.Storage())
	}
}

// TestReconcileCreatesSandbox tests that the reconciler creates a Sandbox
// instead of a Pod with the correct podTemplate.
func TestReconcileCreatesSandbox(t *testing.T) {
	objs := append([]client.Object{ownedNS(t, devNS), newPen()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	ctx := context.Background()

	// Should create sandbox instead of pod
	sandbox := &v1beta1.Sandbox{}
	key := types.NamespacedName{Name: "env-" + penName, Namespace: devNS}
	if err := c.Get(ctx, key, sandbox); err != nil {
		t.Fatalf("sandbox not created: %v", err)
	}

	// Check podTemplate spec matches what ensurePod would have created
	if sandbox.Spec.PodTemplate.Spec.RuntimeClassName != nil {
		t.Errorf("podTemplate.spec.runtimeClassName = %v, want nil for empty runtime class", sandbox.Spec.PodTemplate.Spec.RuntimeClassName)
	}
	ctr := sandbox.Spec.PodTemplate.Spec.Containers[0]
	if ctr.Image != "ghcr.io/caktus/pipen:latest" {
		t.Errorf("podTemplate container image = %q, want cfg default", ctr.Image)
	}
	if ctr.Resources.Requests.Cpu().String() != "4" {
		t.Errorf("podTemplate cpu = %s, want 4", ctr.Resources.Requests.Cpu())
	}
	req, lim := storedEphemeral(ctr.Resources.Requests, ctr.Resources.Limits)
	if req.String() != "20Gi" || lim.String() != "20Gi" {
		t.Errorf("podTemplate ephemeral-storage req/lim = %v/%v, want 20Gi/20Gi (operator default)", req, lim)
	}
	envs := map[string]string{}
	for _, e := range ctr.Env {
		envs[e.Name] = e.Value
	}
	if envs["DEV_USER"] != devNS {
		t.Errorf("DEV_USER = %q, want %q", envs["DEV_USER"], devNS)
	}

	// Check service is false by default
	if sandbox.Spec.Service != nil && *sandbox.Spec.Service {
		t.Errorf("spec.service = %v, want false or nil", sandbox.Spec.Service)
	}

	// Check operatingMode defaults to Running
	if sandbox.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running", sandbox.Spec.OperatingMode)
	}

	// Check no volumeClaimTemplates
	if len(sandbox.Spec.VolumeClaimTemplates) != 0 {
		t.Errorf("volumeClaimTemplates = %v, want empty", sandbox.Spec.VolumeClaimTemplates)
	}

	// Check controller reference
	if len(sandbox.OwnerReferences) != 1 || sandbox.OwnerReferences[0].Kind != "Pen" {
		t.Errorf("sandbox ownerRefs = %+v, want one Pen ownerRef", sandbox.OwnerReferences)
	}
}

// TestReconcileSandboxServiceTrue tests sandbox creation with config.sandboxService = true.
func TestReconcileSandboxServiceTrue(t *testing.T) {
	cfg := testConfig()
	cfg.SandboxService = true
	objs := append([]client.Object{ownedNS(t, devNS), newPen()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	ctx := context.Background()

	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(ctx, types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatalf("sandbox not created: %v", err)
	}

	if sandbox.Spec.Service == nil || !*sandbox.Spec.Service {
		t.Errorf("spec.service = %v, want true", sandbox.Spec.Service)
	}
}

// Helper to create a Sandbox with Ready condition
func readySandbox() *v1beta1.Sandbox {
	sb := &v1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "env-" + penName, Namespace: devNS},
		Spec: v1beta1.SandboxSpec{
			OperatingMode: v1beta1.SandboxOperatingModeRunning,
			SandboxBlueprint: v1beta1.SandboxBlueprint{
				PodTemplate: v1beta1.PodTemplate{
					Spec: corev1.PodSpec{NodeName: "storage-1"},
				},
			},
		},
		Status: v1beta1.SandboxStatus{
			NodeName: "storage-1",
			Conditions: []metav1.Condition{{
				Type:   string(v1beta1.SandboxConditionReady),
				Status: metav1.ConditionTrue,
				Reason: v1beta1.SandboxReasonDependenciesReady,
			}},
		},
	}
	return sb
}

// Helper to create a Sandbox with PodScheduled=False
func unscheduledSandbox() *v1beta1.Sandbox {
	sb := &v1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "env-" + penName, Namespace: devNS},
		Status: v1beta1.SandboxStatus{
			Conditions: []metav1.Condition{{
				Type:    string(v1beta1.SandboxConditionPodScheduled),
				Status:  metav1.ConditionFalse,
				Reason:  "Unschedulable",
				Message: "0/1 nodes are available",
			}},
		},
	}
	return sb
}

// Helper to create a Sandbox with Suspended condition
func suspendedSandbox() *v1beta1.Sandbox {
	sb := &v1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "env-" + penName, Namespace: devNS},
		Spec: v1beta1.SandboxSpec{
			OperatingMode: v1beta1.SandboxOperatingModeSuspended,
		},
		Status: v1beta1.SandboxStatus{
			Conditions: []metav1.Condition{{
				Type:   string(v1beta1.SandboxConditionSuspended),
				Status: metav1.ConditionTrue,
				Reason: v1beta1.SandboxReasonSuspendedPodTerminated,
			}},
		},
	}
	return sb
}

// TestReconcilePausedMapsToSuspended tests that pen.Spec.Paused maps to operatingMode Suspended.
func TestReconcilePausedMapsToSuspended(t *testing.T) {
	pen := newPen()
	pen.Spec.Paused = true
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	ctx := context.Background()

	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(ctx, types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatalf("sandbox not created: %v", err)
	}

	if sandbox.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended", sandbox.Spec.OperatingMode)
	}
}

// TestReconcileTTL tests that pen.Spec.TTL sets sandbox lifecycle.
func TestReconcileTTL(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	ctx := context.Background()

	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(ctx, types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatalf("sandbox not created: %v", err)
	}

	if sandbox.Spec.ShutdownTime == nil {
		t.Error("shutdownTime not set")
	}
	if sandbox.Spec.ShutdownPolicy == nil || *sandbox.Spec.ShutdownPolicy != v1beta1.ShutdownPolicyRetain {
		t.Errorf("shutdownPolicy = %v, want Retain", sandbox.Spec.ShutdownPolicy)
	}
}

// TestReconcileDefaultTTL tests that config.defaultTTL is used when pen.Spec.TTL empty.
func TestReconcileDefaultTTL(t *testing.T) {
	cfg := testConfig()
	cfg.DefaultTTL = "2h"
	pen := newPen()
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	ctx := context.Background()

	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(ctx, types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatalf("sandbox not created: %v", err)
	}

	if sandbox.Spec.ShutdownTime == nil {
		t.Error("shutdownTime not set from defaultTTL")
	}
}

// TestReconcilePenTTLOverridesDefault tests pen TTL overrides config default.
func TestReconcilePenTTLOverridesDefault(t *testing.T) {
	cfg := testConfig()
	cfg.DefaultTTL = "2h"
	pen := newPen()
	pen.Spec.TTL = "30m"
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	ctx := context.Background()

	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(ctx, types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatalf("sandbox not created: %v", err)
	}

	if sandbox.Spec.ShutdownTime == nil {
		t.Error("shutdownTime not set")
	}
}

// TestReconcileInvalidTTLFails tests invalid TTL duration fails.
func TestReconcileInvalidTTLFails(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "not-a-duration"
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed for invalid TTL", p.Status.Phase)
	}
	if !strings.Contains(p.Status.Message, "invalid TTL") {
		t.Errorf("message = %q, want 'invalid TTL'", p.Status.Message)
	}
}

// TestReconcileSuspendedSandboxStatus tests that a suspended sandbox
// reports PhaseSuspended in pen status.
func TestReconcileSuspendedSandboxStatus(t *testing.T) {
	pen := newPen()
	pen.Spec.Paused = true
	suspendedSB := suspendedSandbox()
	objs := append([]client.Object{ownedNS(t, devNS), pen, suspendedSB, svcWithIngress("", "")}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseSuspended {
		t.Errorf("phase = %q, want Suspended", p.Status.Phase)
	}
}

// TestReconcileSandboxReconcilerErrorFails tests that a sandbox
// ReconcilerError condition fails the pen with the sandbox message.
func TestReconcileSandboxReconcilerErrorFails(t *testing.T) {
	sandbox := &v1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "env-" + penName, Namespace: devNS},
		Status: v1beta1.SandboxStatus{Conditions: []metav1.Condition{{
			Type:    string(v1beta1.SandboxConditionReady),
			Status:  metav1.ConditionFalse,
			Reason:  v1beta1.SandboxReasonReconcilerError,
			Message: "sandbox pod creation failed",
		}}},
	}
	objs := append([]client.Object{ownedNS(t, devNS), newPen(), sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed", p.Status.Phase)
	}
	if p.Status.Message != "sandbox pod creation failed" {
		t.Errorf("message = %q, want sandbox error", p.Status.Message)
	}
}

// TestReconcileSandboxInvalidConfigurationFails tests that the permanent
// InvalidConfiguration reason fails the pen (no retry loop).
func TestReconcileSandboxInvalidConfigurationFails(t *testing.T) {
	sandbox := &v1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "env-" + penName, Namespace: devNS},
		Status: v1beta1.SandboxStatus{Conditions: []metav1.Condition{{
			Type:    string(v1beta1.SandboxConditionReady),
			Status:  metav1.ConditionFalse,
			Reason:  v1beta1.SandboxReasonInvalidConfiguration,
			Message: "invalid pod template",
		}}},
	}
	objs := append([]client.Object{ownedNS(t, devNS), newPen(), sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed", p.Status.Phase)
	}
	if p.Status.Message != "invalid pod template" {
		t.Errorf("message = %q, want sandbox error", p.Status.Message)
	}
}

func TestReconcileUnscheduledSandboxCreates(t *testing.T) {
	objs := append([]client.Object{ownedNS(t, devNS), newPen(), unscheduledSandbox()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	res := reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseCreating {
		t.Errorf("phase = %q, want Creating", p.Status.Phase)
	}
	if p.Status.Message != "0/1 nodes are available" {
		t.Errorf("message = %q, want scheduler message", p.Status.Message)
	}
	if res.RequeueAfter != requeueCreating {
		t.Errorf("RequeueAfter = %v, want %v", res.RequeueAfter, requeueCreating)
	}
}

func TestReconcileTTLUsesFixedClock(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	sandbox := getSandbox(t, c)
	want := "2026-11-24T09:00:00Z"
	if got := sandbox.Spec.ShutdownTime.UTC().Format(time.RFC3339); got != want {
		t.Errorf("shutdownTime = %q, want %q", got, want)
	}
	if got := sandbox.Annotations[effectiveTTLAnnotation]; got != "1h" {
		t.Errorf("effective TTL = %q, want 1h", got)
	}
}

func TestReconcileTTLChangeResetsShutdownTime(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "2h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithTTL("1h", &oldTime)
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	want := "2026-11-24T10:00:00Z"
	if got.Spec.ShutdownTime.UTC().Format(time.RFC3339) != want {
		t.Errorf("shutdownTime = %v, want %s", got.Spec.ShutdownTime, want)
	}
	if got.Annotations[effectiveTTLAnnotation] != "2h" {
		t.Errorf("effective TTL = %q, want 2h", got.Annotations[effectiveTTLAnnotation])
	}
}

func TestReconcileUnchangedTTLKeepsShutdownTime(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithTTL("1h", &oldTime)
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	for i := 0; i < 2; i++ {
		reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8+i, 0, 0, 0, time.UTC))
	}
	got := getSandbox(t, c)
	if !got.Spec.ShutdownTime.Equal(&oldTime) {
		t.Errorf("shutdownTime = %v, want unchanged %v", got.Spec.ShutdownTime, oldTime)
	}
	if got.ResourceVersion != sandbox.ResourceVersion {
		t.Errorf("sandbox updated on unchanged TTL: resourceVersion %q, want %q", got.ResourceVersion, sandbox.ResourceVersion)
	}
}

func TestReconcileRemovedTTLClearsLifecycle(t *testing.T) {
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithTTL("1h", &oldTime)
	retain := v1beta1.ShutdownPolicyRetain
	sandbox.Spec.ShutdownPolicy = &retain
	objs := append([]client.Object{ownedNS(t, devNS), newPen(), sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	if got.Spec.ShutdownTime != nil || got.Spec.ShutdownPolicy != nil {
		t.Errorf("lifecycle = %+v, want empty", got.Spec.Lifecycle)
	}
	if got.Annotations[effectiveTTLAnnotation] != "" {
		t.Errorf("effective TTL = %q, want empty", got.Annotations[effectiveTTLAnnotation])
	}
}

func TestReconcileExpiredSandboxResetsShutdownTimeAtFixedClock(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	sandbox := sandboxWithTTL("1h", &oldTime)
	sandbox.Status.Conditions = []metav1.Condition{{
		Type: string(v1beta1.SandboxConditionReady), Status: metav1.ConditionFalse, Reason: v1beta1.SandboxReasonExpired,
	}}
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	want := "2026-11-24T09:00:00Z"
	if got.Spec.ShutdownTime.UTC().Format(time.RFC3339) != want {
		t.Errorf("shutdownTime = %v, want %s", got.Spec.ShutdownTime, want)
	}
}

// TestReconcileResumeFromSuspendedResetsShutdownTime: pause then resume
// with an unchanged TTL must stamp a fresh shutdownTime. Without it, the
// agent-sandbox controller expires the pod again right after resume when
// the old shutdownTime is already in the past.
func TestReconcileResumeFromSuspendedResetsShutdownTime(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	sandbox := suspendedSandboxWithTTL("1h", &oldTime)
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running", got.Spec.OperatingMode)
	}
	want := "2026-11-24T09:00:00Z"
	if got.Spec.ShutdownTime.UTC().Format(time.RFC3339) != want {
		t.Errorf("shutdownTime = %v, want fresh %s", got.Spec.ShutdownTime, want)
	}
}

// TestReconcileResumeStampsOnce: the fresh shutdownTime from the resume
// must survive later plain reconciles, not move on every pass (the
// update-every-reconcile loop fixed in the TTL reset change).
func TestReconcileResumeStampsOnce(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	sandbox := suspendedSandboxWithTTL("1h", &oldTime)
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC))
	resumed := getSandbox(t, c)
	if resumed.Spec.ShutdownTime.UTC().Format(time.RFC3339) != "2026-11-24T09:00:00Z" {
		t.Fatalf("shutdownTime = %v, want fresh 2026-11-24T09:00:00Z", resumed.Spec.ShutdownTime)
	}
	for i := 1; i <= 2; i++ {
		reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8+i, 0, 0, 0, time.UTC))
		got := getSandbox(t, c)
		if !got.Spec.ShutdownTime.Equal(resumed.Spec.ShutdownTime) {
			t.Errorf("reconcile %d: shutdownTime = %v, want unchanged %v",
				i, got.Spec.ShutdownTime, resumed.Spec.ShutdownTime)
		}
		if got.ResourceVersion != resumed.ResourceVersion {
			t.Errorf("reconcile %d: sandbox updated: resourceVersion %q, want %q",
				i, got.ResourceVersion, resumed.ResourceVersion)
		}
	}
}

func getSandbox(t *testing.T, c client.Client) *v1beta1.Sandbox {
	t.Helper()
	sandbox := &v1beta1.Sandbox{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, sandbox); err != nil {
		t.Fatal(err)
	}
	return sandbox
}

// containerResources builds the env container requests and limits (equal
// values) from cpu, memory and ephemeral-storage strings.
func containerResources(cpu, memory, ephemeral string) corev1.ResourceRequirements {
	parse := func(s string) resource.Quantity {
		q, err := resource.ParseQuantity(s)
		if err != nil {
			panic(err)
		}
		return q
	}
	res := corev1.ResourceList{
		corev1.ResourceCPU:              parse(cpu),
		corev1.ResourceMemory:           parse(memory),
		corev1.ResourceEphemeralStorage: parse(ephemeral),
	}
	return corev1.ResourceRequirements{Requests: res, Limits: res}
}

// storedEphemeral returns the stored ephemeral-storage request and limit
// of a container.
func storedEphemeral(req, lim corev1.ResourceList) (resource.Quantity, resource.Quantity) {
	return req[corev1.ResourceEphemeralStorage], lim[corev1.ResourceEphemeralStorage]
}

// sandboxWithEnvResources is a running sandbox with the env container
// (cpu, memory and ephemeral-storage requests and limits), the stored
// effective TTL annotation, and a matching service.
func sandboxWithEnvResources(ttl string, shutdownTime *metav1.Time, cpu, memory, ephemeral string) *v1beta1.Sandbox {
	sb := sandboxWithTTL(ttl, shutdownTime)
	sb.Spec.PodTemplate.Spec.Containers = []corev1.Container{{
		Name:      "env",
		Resources: containerResources(cpu, memory, ephemeral),
	}}
	return sb
}

// TestReconcileUnchangedResourcesIsNoOp: an unchanged spec must not touch
// the sandbox. This pins the update-once behavior of the converge path.
func TestReconcileUnchangedResourcesIsNoOp(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	if got.ResourceVersion != sandbox.ResourceVersion {
		t.Errorf("sandbox updated on unchanged spec: resourceVersion %q, want %q", got.ResourceVersion, sandbox.ResourceVersion)
	}
}

// TestReconcileResourceMismatchPatchesTemplateAndSuspends: a cpu or
// memory resize (an explicit spec value) patches the stored podTemplate
// and sets the sandbox to Suspended, so the sandbox controller deletes
// the pod and starts one from the new template.
func TestReconcileResourceMismatchPatchesTemplateAndSuspends(t *testing.T) {
	pen := newPen()
	pen.Spec.CPU = "4"
	pen.Spec.Memory = "8Gi"
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "2", "4Gi", "20Gi")
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	ctr := got.Spec.PodTemplate.Spec.Containers[0]
	if ctr.Resources.Requests.Cpu().String() != "4" || ctr.Resources.Limits.Cpu().String() != "4" {
		t.Errorf("cpu req/lim = %v/%v, want 4/4", ctr.Resources.Requests[corev1.ResourceCPU], ctr.Resources.Limits[corev1.ResourceCPU])
	}
	if ctr.Resources.Requests.Memory().String() != "8Gi" || ctr.Resources.Limits.Memory().String() != "8Gi" {
		t.Errorf("memory req/lim = %v/%v, want 8Gi/8Gi", ctr.Resources.Requests[corev1.ResourceMemory], ctr.Resources.Limits[corev1.ResourceMemory])
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended", got.Spec.OperatingMode)
	}
}

// TestReconcilePausedPenGetsTemplateWithoutModeChange: a paused pen whose
// size changes gets the podTemplate update only. The sandbox stays in its
// current Suspended mode.
func TestReconcilePausedPenGetsTemplateWithoutModeChange(t *testing.T) {
	pen := newPen()
	pen.Spec.Paused = true
	pen.Spec.CPU = "4"
	pen.Spec.Memory = "8Gi"
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "2", "4Gi", "20Gi")
	sandbox.Spec.OperatingMode = v1beta1.SandboxOperatingModeSuspended
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	ctr := got.Spec.PodTemplate.Spec.Containers[0]
	if ctr.Resources.Requests.Cpu().String() != "4" || ctr.Resources.Limits.Cpu().String() != "4" {
		t.Errorf("cpu req/lim = %v/%v, want 4/4", ctr.Resources.Requests[corev1.ResourceCPU], ctr.Resources.Limits[corev1.ResourceCPU])
	}
	if ctr.Resources.Requests.Memory().String() != "8Gi" || ctr.Resources.Limits.Memory().String() != "8Gi" {
		t.Errorf("memory req/lim = %v/%v, want 8Gi/8Gi", ctr.Resources.Requests[corev1.ResourceMemory], ctr.Resources.Limits[corev1.ResourceMemory])
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended (no mode change for a paused pen)", got.Spec.OperatingMode)
	}
}

// TestReconcileConfigChangeDoesNotMoveEmptySpecPen: the config defaults
// feed pens created afterwards only. A pen that pins no cpu, memory or
// disk size keeps the size it was created with when the config changes.
func TestReconcileConfigChangeDoesNotMoveEmptySpecPen(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	pvc := persistPVC("10Gi", "10Gi", "mayastor-2")
	cfg := testConfig()
	cfg.CPU = "8"
	cfg.Memory = "16Gi"
	cfg.DiskSize = "20Gi"
	objs := []client.Object{ownedNS(t, devNS), pen, sandbox, pvc, storageClassObj(true), svcWithIngress("", "")}
	objs = append(objs, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	gotPVC := getPersistPVC(t, c)
	if gotPVC.ResourceVersion != pvc.ResourceVersion {
		t.Errorf("pvc updated on config change: resourceVersion %q, want %q", gotPVC.ResourceVersion, pvc.ResourceVersion)
	}
	if _, ok := gotPVC.Annotations[diskExpandAnnotationKey]; ok {
		t.Error("expand stamp set on a config change, want none")
	}
	if gotPVC.Spec.Resources.Requests.Storage().String() != "10Gi" {
		t.Errorf("pvc size = %s, want unchanged 10Gi", gotPVC.Spec.Resources.Requests.Storage())
	}
	got := getSandbox(t, c)
	if got.ResourceVersion != sandbox.ResourceVersion {
		t.Errorf("sandbox updated on config change: resourceVersion %q, want %q", got.ResourceVersion, sandbox.ResourceVersion)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running (no mode change)", got.Spec.OperatingMode)
	}
	ctr := got.Spec.PodTemplate.Spec.Containers[0]
	if ctr.Resources.Requests.Cpu().String() != "4" || ctr.Resources.Limits.Cpu().String() != "4" {
		t.Errorf("cpu req/lim = %v/%v, want unchanged 4/4", ctr.Resources.Requests[corev1.ResourceCPU], ctr.Resources.Limits[corev1.ResourceCPU])
	}
	if ctr.Resources.Requests.Memory().String() != "8Gi" || ctr.Resources.Limits.Memory().String() != "8Gi" {
		t.Errorf("memory req/lim = %v/%v, want unchanged 8Gi/8Gi", ctr.Resources.Requests[corev1.ResourceMemory], ctr.Resources.Limits[corev1.ResourceMemory])
	}
	p := getPen(t, c)
	if p.Status.Phase == v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want not Failed (message %q)", p.Status.Phase, p.Status.Message)
	}
}

// TestReconcileEphemeralStorageOverride: spec.ephemeralStorage overrides
// the operator default in the created sandbox.
func TestReconcileEphemeralStorageOverride(t *testing.T) {
	pen := newPen()
	pen.Spec.EphemeralStorage = "5Gi"
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	got := getSandbox(t, c)
	ctr := got.Spec.PodTemplate.Spec.Containers[0]
	req, lim := storedEphemeral(ctr.Resources.Requests, ctr.Resources.Limits)
	if req.String() != "5Gi" || lim.String() != "5Gi" {
		t.Errorf("ephemeral-storage req/lim = %v/%v, want 5Gi/5Gi (spec override)", req, lim)
	}
}

// TestReconcileMissingEphemeralStorageConverges: a sandbox stored before
// this feature has no ephemeral-storage entry at all (client-go reads it
// back as nil). The first reconcile converges exactly once: the stored
// template gets the operator default, the unpaused pen goes through
// Suspended so the pod restarts from the new template, and the next pass
// is a no-op.
func TestReconcileMissingEphemeralStorageConverges(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	ctr := &sandbox.Spec.PodTemplate.Spec.Containers[0]
	delete(ctr.Resources.Requests, corev1.ResourceEphemeralStorage)
	delete(ctr.Resources.Limits, corev1.ResourceEphemeralStorage)
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox, terminatingPod()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	gotCtr := got.Spec.PodTemplate.Spec.Containers[0]
	req, lim := storedEphemeral(gotCtr.Resources.Requests, gotCtr.Resources.Limits)
	if req.String() != "20Gi" || lim.String() != "20Gi" {
		t.Errorf("ephemeral-storage req/lim = %v/%v, want 20Gi/20Gi after convergence", req, lim)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended (the pod restarts from the new template)", got.Spec.OperatingMode)
	}
	reconcileOnceWith(t, c, devNS, testConfig())
	again := getSandbox(t, c)
	if again.ResourceVersion != got.ResourceVersion {
		t.Errorf("sandbox updated on the second pass: resourceVersion %q, want %q", again.ResourceVersion, got.ResourceVersion)
	}
}

// TestReconcileConfigEphemeralChangeConvergesEmptySpecPen: a pen that
// pins no ephemeral-storage follows the operator default, so changing
// that default converges every pen once (a Suspended cycle restarts the
// pod) and the next pass is a no-op.
func TestReconcileConfigEphemeralChangeConvergesEmptySpecPen(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	cfg := testConfig()
	cfg.EphemeralStorage = "40Gi"
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox, terminatingPod()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	got := getSandbox(t, c)
	gotCtr := got.Spec.PodTemplate.Spec.Containers[0]
	req, lim := storedEphemeral(gotCtr.Resources.Requests, gotCtr.Resources.Limits)
	if req.String() != "40Gi" || lim.String() != "40Gi" {
		t.Errorf("ephemeral-storage req/lim = %v/%v, want 40Gi/40Gi after the config change", req, lim)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended (the pod restarts with the new limit)", got.Spec.OperatingMode)
	}
	reconcileOnceWith(t, c, devNS, cfg)
	again := getSandbox(t, c)
	if again.ResourceVersion != got.ResourceVersion {
		t.Errorf("sandbox updated on the second pass: resourceVersion %q, want %q", again.ResourceVersion, got.ResourceVersion)
	}
}

// TestReconcileInvalidEphemeralStorageFails: an unparseable
// spec.ephemeralStorage fails the pen and the message names the field.
func TestReconcileInvalidEphemeralStorageFails(t *testing.T) {
	pen := newPen()
	pen.Spec.EphemeralStorage = "banana"
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed for invalid ephemeralStorage", p.Status.Phase)
	}
	if !strings.Contains(p.Status.Message, "ephemeralStorage") {
		t.Errorf("message = %q, want it to name ephemeralStorage", p.Status.Message)
	}
}

// suspendedSandboxWithTTL is a suspended sandbox after the pod is gone:
// operatingMode Suspended, an existing shutdownTime, the stored effective
// TTL annotation, and the Suspended condition True with reason
// PodTerminated.
func suspendedSandboxWithTTL(ttl string, shutdownTime *metav1.Time) *v1beta1.Sandbox {
	sb := sandboxWithTTL(ttl, shutdownTime)
	sb.Spec.OperatingMode = v1beta1.SandboxOperatingModeSuspended
	sb.Status.Conditions = []metav1.Condition{{
		Type:   string(v1beta1.SandboxConditionSuspended),
		Status: metav1.ConditionTrue,
		Reason: v1beta1.SandboxReasonSuspendedPodTerminated,
	}}
	return sb
}

// terminatingPod returns a pod that is being deleted: a deletionTimestamp
// and a finalizer keep it in the store, as a pod the runtime has not
// finished tearing down.
func terminatingPod() *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "env-" + penName, Namespace: devNS,
			Finalizers:        []string{"pipen.test/finalizer"},
			DeletionTimestamp: ptrTime(time.Date(2026, 11, 24, 7, 30, 0, 0, time.UTC)),
		},
	}
	p.Status.Phase = corev1.PodRunning
	return p
}

func ptrTime(tm time.Time) *metav1.Time { return &metav1.Time{Time: tm} }

// TestReconcileTerminatingPodDoesNotFlip: while the pod still exists and is
// terminating (Suspended condition reason PodTerminating), the reconcile
// keeps the sandbox Suspended and does not re-stamp the TTL. The flip must
// not land while the old pod is around: it would keep the old template.
func TestReconcileTerminatingPodDoesNotFlip(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	sandbox := suspendedSandboxWithTTL("1h", &oldTime)
	sandbox.Status.Conditions[0].Reason = v1beta1.SandboxReasonSuspendedPodTerminating
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox, terminatingPod()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC))
	got := getSandbox(t, c)
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended while the pod is still terminating", got.Spec.OperatingMode)
	}
	if !got.Spec.ShutdownTime.Equal(&oldTime) {
		t.Errorf("shutdownTime = %v, want unchanged %v (no re-stamp)", got.Spec.ShutdownTime, oldTime)
	}
	if got.ResourceVersion != sandbox.ResourceVersion {
		t.Errorf("sandbox updated: resourceVersion %q, want %q", got.ResourceVersion, sandbox.ResourceVersion)
	}
}

// TestReconcileResumeFlipsWhenPodGoneButConditionLags: the CI deadlock
// (run 48229560732, e2e "Resume restarts the pod and resets the TTL"): an
// unpaused pen, a sandbox in Suspended mode, the pod really gone, but the
// agent-sandbox controller's Suspended condition not yet at
// True/PodTerminated. The condition is a mirror of the pod state that lags
// it, and it can stay behind for minutes when the controller is slow or
// restarting. The operator must flip on the pod's own absence, read
// straight from the API, or it paces in Creating forever and the TTL is
// never re-stamped.
func TestReconcileResumeFlipsWhenPodGoneButConditionLags(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	sandbox := suspendedSandboxWithTTL("1h", &oldTime)
	sandbox.Status.Conditions[0].Reason = v1beta1.SandboxReasonSuspendedPodTerminating
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	res := reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC))
	got := getSandbox(t, c)
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running (pod gone, flip even if the condition lags)", got.Spec.OperatingMode)
	}
	want := "2026-11-24T09:00:00Z"
	if got.Spec.ShutdownTime.UTC().Format(time.RFC3339) != want {
		t.Errorf("shutdownTime = %v, want fresh %s", got.Spec.ShutdownTime, want)
	}
	if res.RequeueAfter != requeueCreating {
		t.Errorf("RequeueAfter = %v, want %v so the flip is observed", res.RequeueAfter, requeueCreating)
	}
}

// TestReconcileResumeFlipsToRunningAndRequeues: the resize flip. An
// unpaused pen, a Suspended sandbox whose pod is gone. The reconcile
// flips the sandbox back to Running and must requeue: the operator
// watches no Sandbox, so only a requeue lets the pen observe the flip.
func TestReconcileResumeFlipsToRunningAndRequeues(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	sandbox := suspendedSandboxWithTTL("1h", &oldTime)
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	res := reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC))
	got := getSandbox(t, c)
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running after the flip", got.Spec.OperatingMode)
	}
	if res.RequeueAfter != requeueCreating {
		t.Errorf("RequeueAfter = %v, want %v so the flip is observed", res.RequeueAfter, requeueCreating)
	}
}

// TestReconcilePausedPenInSuspendedStateDoesNotFlip: a user-paused pen in
// the same state keeps the sandbox Suspended (the gate holds) and writes
// no spec, but still paces at the 10s requeue.
func TestReconcilePausedPenInSuspendedStateDoesNotFlip(t *testing.T) {
	pen := newPen()
	pen.Spec.Paused = true
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	sandbox := suspendedSandboxWithTTL("1h", &oldTime)
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	res := reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC))
	got := getSandbox(t, c)
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended (gate holds for a paused pen)", got.Spec.OperatingMode)
	}
	if got.ResourceVersion != sandbox.ResourceVersion {
		t.Errorf("sandbox updated: resourceVersion %q, want %q", got.ResourceVersion, sandbox.ResourceVersion)
	}
	if res.RequeueAfter != requeueCreating {
		t.Errorf("RequeueAfter = %v, want %v (a paused pen paces)", res.RequeueAfter, requeueCreating)
	}
	if p := getPen(t, c); p.Spec != pen.Spec {
		t.Errorf("pen spec = %+v, want unchanged %+v", p.Spec, pen.Spec)
	}
}

func sandboxWithTTL(ttl string, shutdownTime *metav1.Time) *v1beta1.Sandbox {
	service := false
	return &v1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name: "env-" + penName, Namespace: devNS,
			Annotations: map[string]string{effectiveTTLAnnotation: ttl},
		},
		Spec: v1beta1.SandboxSpec{
			SandboxBlueprint: v1beta1.SandboxBlueprint{Service: &service},
			OperatingMode:    v1beta1.SandboxOperatingModeRunning,
			Lifecycle:        v1beta1.Lifecycle{ShutdownTime: shutdownTime},
		},
	}
}

func egressPolicy(t *testing.T, c client.Client) *networkingv1.NetworkPolicy {
	t.Helper()
	policy := &networkingv1.NetworkPolicy{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-egress", Namespace: devNS}, policy); err != nil {
		t.Fatalf("egress NetworkPolicy not created: %v", err)
	}
	return policy
}

// A pen with spec.egress and configured hosts gets an egress policy that
// selects its pod, allows only DNS and the configured hosts, and is owned
// by the Pen.
func TestReconcileEgressNetworkPolicy(t *testing.T) {
	pen := newPen()
	pen.Spec.Egress = true
	cfg := testConfig()
	cfg.EgressHosts = []string{"llm.example.net", "proxy.golang.org"}
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)

	policy := egressPolicy(t, c)
	if len(policy.OwnerReferences) != 1 || policy.OwnerReferences[0].Kind != "Pen" || policy.OwnerReferences[0].Name != penName {
		t.Errorf("ownerRefs = %+v, want one Pen controller ref", policy.OwnerReferences)
	}
	if policy.OwnerReferences[0].Controller == nil || !*policy.OwnerReferences[0].Controller {
		t.Error("ownerRef is not a controller ref")
	}
	if got := policy.Spec.PodSelector.MatchLabels; got[ownerLabel] != penName || len(got) != 1 {
		t.Errorf("podSelector = %v, want %s=%s only", got, ownerLabel, penName)
	}
	if len(policy.Spec.PolicyTypes) != 1 || policy.Spec.PolicyTypes[0] != networkingv1.PolicyTypeEgress {
		t.Errorf("policyTypes = %v, want [Egress]", policy.Spec.PolicyTypes)
	}
	if len(policy.Spec.Egress) != 3 {
		t.Fatalf("egress rules = %d, want 3 (DNS + 2 hosts)", len(policy.Spec.Egress))
	}

	// Rule 1 is the kube-dns rule from the dev-namespace chart.
	dns := policy.Spec.Egress[0]
	if len(dns.To) != 1 {
		t.Fatalf("DNS rule peers = %d, want 1", len(dns.To))
	}
	peer := dns.To[0]
	if peer.IPBlock != nil {
		t.Error("DNS rule must select kube-dns pods, not an ipBlock")
	}
	if peer.NamespaceSelector == nil || peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" {
		t.Errorf("DNS namespaceSelector = %v, want kubernetes.io/metadata.name=kube-system", peer.NamespaceSelector)
	}
	if peer.PodSelector == nil || peer.PodSelector.MatchLabels["k8s-app"] != "kube-dns" {
		t.Errorf("DNS podSelector = %v, want k8s-app=kube-dns", peer.PodSelector)
	}
	if len(dns.Ports) != 2 {
		t.Fatalf("DNS ports = %d, want 2 (TCP and UDP 53)", len(dns.Ports))
	}
	for i, protocol := range []corev1.Protocol{corev1.ProtocolTCP, corev1.ProtocolUDP} {
		if dns.Ports[i].Protocol == nil || *dns.Ports[i].Protocol != protocol {
			t.Errorf("DNS port %d protocol = %v, want %s", i, dns.Ports[i].Protocol, protocol)
		}
		if dns.Ports[i].Port == nil || dns.Ports[i].Port.IntValue() != 53 {
			t.Errorf("DNS port %d = %v, want 53", i, dns.Ports[i].Port)
		}
	}

	// One ipBlock rule per configured host, in config order.
	for i, host := range []string{"llm.example.net", "proxy.golang.org"} {
		rule := policy.Spec.Egress[i+1]
		if len(rule.To) != 1 || rule.To[0].IPBlock == nil {
			t.Fatalf("rule %d = %+v, want one ipBlock peer", i+1, rule)
		}
		if rule.To[0].IPBlock.CIDR != host {
			t.Errorf("rule %d cidr = %q, want %q", i+1, rule.To[0].IPBlock.CIDR, host)
		}
		if len(rule.Ports) != 0 {
			t.Errorf("rule %d ports = %v, want all ports", i+1, rule.Ports)
		}
	}
}

// A changed host list must replace the old allow rules. An unchanged list
// must not update the policy again.
func TestReconcileEgressPolicyConvergesHostChanges(t *testing.T) {
	pen := newPen()
	pen.Spec.Egress = true
	cfg := testConfig()
	cfg.EgressHosts = []string{"a.example"}
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)

	created := egressPolicy(t, c)
	if got := created.Spec.Egress[1].To[0].IPBlock.CIDR; got != "a.example" {
		t.Fatalf("initial host cidr = %q, want a.example", got)
	}
	reconcileOnceWith(t, c, devNS, cfg)
	stable := egressPolicy(t, c)
	if stable.ResourceVersion != created.ResourceVersion {
		t.Errorf("unchanged hosts updated policy: resourceVersion %q, want %q", stable.ResourceVersion, created.ResourceVersion)
	}

	cfg.EgressHosts = []string{"b.example"}
	reconcileOnceWith(t, c, devNS, cfg)
	updated := egressPolicy(t, c)
	if len(updated.Spec.Egress) != 2 {
		t.Fatalf("egress rules = %d, want DNS and one host", len(updated.Spec.Egress))
	}
	if got := updated.Spec.Egress[1].To[0].IPBlock.CIDR; got != "b.example" {
		t.Errorf("replacement host cidr = %q, want b.example", got)
	}
	if updated.ResourceVersion == created.ResourceVersion {
		t.Error("changed hosts did not update policy resourceVersion")
	}
}

func TestReconcileNoEgressNetworkPolicyByDefault(t *testing.T) {
	pen := newPen()
	cfg := testConfig()
	cfg.EgressHosts = []string{"llm.example.net"}
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	policy := &networkingv1.NetworkPolicy{}
	err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-egress", Namespace: devNS}, policy)
	if !apierrors.IsNotFound(err) {
		t.Errorf("egress policy with spec.egress off: err = %v, want NotFound", err)
	}
}

func TestReconcileNoEgressNetworkPolicyWithoutHosts(t *testing.T) {
	pen := newPen()
	pen.Spec.Egress = true
	objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	policy := &networkingv1.NetworkPolicy{}
	err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-egress", Namespace: devNS}, policy)
	if !apierrors.IsNotFound(err) {
		t.Errorf("egress policy with empty egressHosts: err = %v, want NotFound", err)
	}
}

func TestReconcileEgressPolicyDeletedWhenFlagOff(t *testing.T) {
	pen := newPen()
	existing := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: penName + "-egress", Namespace: devNS},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{ownerLabel: penName}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		},
	}
	cfg := testConfig()
	cfg.EgressHosts = []string{"llm.example.net"}
	objs := append([]client.Object{ownedNS(t, devNS), pen, existing}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, cfg)
	policy := &networkingv1.NetworkPolicy{}
	err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-egress", Namespace: devNS}, policy)
	if !apierrors.IsNotFound(err) {
		t.Errorf("egress policy after spec.egress off: err = %v, want NotFound (deleted)", err)
	}
}

func TestReconcileEgressPolicyDeletedWhenHostsEmpty(t *testing.T) {
	pen := newPen()
	pen.Spec.Egress = true
	existing := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: penName + "-egress", Namespace: devNS},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{ownerLabel: penName}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		},
	}
	objs := append([]client.Object{ownedNS(t, devNS), pen, existing}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnce(t, c)
	policy := &networkingv1.NetworkPolicy{}
	err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-egress", Namespace: devNS}, policy)
	if !apierrors.IsNotFound(err) {
		t.Errorf("egress policy after egressHosts emptied: err = %v, want NotFound (deleted)", err)
	}
}

func TestReconcileSandboxDeleteRecreatesPod(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	// Create a sandbox that will be deleted
	sandbox := &v1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "env-" + penName, Namespace: devNS},
		Spec: v1beta1.SandboxSpec{
			OperatingMode: v1beta1.SandboxOperatingModeRunning,
			SandboxBlueprint: v1beta1.SandboxBlueprint{
				PodTemplate: v1beta1.PodTemplate{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "env", Image: "old/image:old"}},
					},
				},
			},
		},
	}
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)

	// Delete the sandbox
	if err := c.Delete(context.Background(), sandbox); err != nil {
		t.Fatalf("delete sandbox: %v", err)
	}

	// Reconcile should recreate it
	reconcileOnce(t, c)

	// Verify sandbox was recreated with the persist block PVC volume
	newSandbox := &v1beta1.Sandbox{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "env-" + penName, Namespace: devNS}, newSandbox); err != nil {
		t.Fatalf("sandbox not recreated: %v", err)
	}

	// Check that the persist volume references the persist PVC
	hasPersistVolume := false
	for _, vol := range newSandbox.Spec.PodTemplate.Spec.Volumes {
		if vol.Name == "persist" && vol.PersistentVolumeClaim != nil && vol.PersistentVolumeClaim.ClaimName == penName+"-persist" {
			hasPersistVolume = true
			break
		}
	}
	if !hasPersistVolume {
		t.Error("recreated sandbox missing persist block PVC volume")
	}

	// Check that the persist PVC still exists (wasn't deleted)
	pvc := &corev1.PersistentVolumeClaim{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-persist", Namespace: devNS}, pvc); err != nil {
		t.Errorf("persist PVC missing after sandbox recreation: %v", err)
	}
}

// --- Home PVC expansion ---

// diskExpandAnnotationKey is the wire key the operator stamps on a persist
// grow. The test pins the literal key, not the production constant, so a
// rename cannot drift from the stored value.
const diskExpandAnnotationKey = "pipen.dev/disk-expand-at"

func mustQty(s string) resource.Quantity {
	q, err := resource.ParseQuantity(s)
	if err != nil {
		panic(err)
	}
	return q
}

// persistPVC returns a persist block PVC with the given spec size and
// provisioned capacity ("" for none yet). An empty scName leaves
// StorageClassName unset, so the claim binds to the cluster default.
func persistPVC(size, capacity, scName string) *corev1.PersistentVolumeClaim {
	block := corev1.PersistentVolumeBlock
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: penName + "-persist", Namespace: devNS},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			VolumeMode:  &block,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: mustQty(size)},
			},
		},
	}
	if capacity != "" {
		pvc.Status.Phase = corev1.ClaimBound
		pvc.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: mustQty(capacity)}
	}
	if scName != "" {
		pvc.Spec.StorageClassName = &scName
	}
	return pvc
}

// storageClassObj returns the mayastor-2 StorageClass the test config
// names, with the given AllowVolumeExpansion.
func storageClassObj(allowExpansion bool) *storagev1.StorageClass {
	return &storagev1.StorageClass{
		ObjectMeta:           metav1.ObjectMeta{Name: "mayastor-2"},
		AllowVolumeExpansion: &allowExpansion,
	}
}

func getPersistPVC(t *testing.T, c client.Client) *corev1.PersistentVolumeClaim {
	t.Helper()
	pvc := &corev1.PersistentVolumeClaim{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-persist", Namespace: devNS}, pvc); err != nil {
		t.Fatalf("get persist pvc: %v", err)
	}
	return pvc
}

// persistGrowObjects is the object set for a persist-disk-grow reconcile: a Ready
// sandbox and service (so the pen can reach Ready), the given pen and
// PVC, extra objects (for example a StorageClass), and the dev bootstrap
// objects.
func persistGrowObjects(t *testing.T, pen *v1alpha1.Pen, pvc *corev1.PersistentVolumeClaim, extra ...client.Object) []client.Object {
	objs := []client.Object{
		ownedNS(t, devNS), pen, pvc, readySandbox(),
		svcWithIngress("tobias-smoke.ts.example.net", ""),
	}
	objs = append(objs, extra...)
	return append(objs, devObjects(devNS)...)
}

// A larger diskSize patches the claim to the new size, stamps when the
// grow started, and reports the grow in the pen status (still Ready).
func TestHomeGrowPatchesPVCAndStampsAnnotation(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "20Gi"
	pvc := persistPVC("10Gi", "10Gi", "mayastor-2")
	c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
	reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC))

	got := getPersistPVC(t, c)
	if got.Spec.Resources.Requests.Storage().String() != "20Gi" {
		t.Errorf("pvc size = %s, want 20Gi", got.Spec.Resources.Requests.Storage())
	}
	if got.Annotations[diskExpandAnnotationKey] != "2026-11-24T08:00:00Z" {
		t.Errorf("expand stamp = %q, want 2026-11-24T08:00:00Z", got.Annotations[diskExpandAnnotationKey])
	}
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseReady || !p.Status.Ready {
		t.Errorf("phase = %q ready = %v, want Ready/true while the grow is in flight", p.Status.Phase, p.Status.Ready)
	}
	if p.Status.Message != "growing disk to 20Gi" {
		t.Errorf("message = %q, want %q", p.Status.Message, "growing disk to 20Gi")
	}
}

// A smaller diskSize fails the pen; the claim is left untouched.
func TestHomeShrinkFailsGrowOnly(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "5Gi"
	pvc := persistPVC("10Gi", "10Gi", "mayastor-2")
	c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed", p.Status.Phase)
	}
	if !strings.Contains(p.Status.Message, "disk size can only grow") {
		t.Errorf("message = %q, want 'disk size can only grow'", p.Status.Message)
	}
	got := getPersistPVC(t, c)
	if got.Spec.Resources.Requests.Storage().String() != "10Gi" {
		t.Errorf("pvc size = %s, want unchanged 10Gi", got.Spec.Resources.Requests.Storage())
	}
	if _, ok := got.Annotations[diskExpandAnnotationKey]; ok {
		t.Error("expand stamp set on a shrink, want none")
	}
}

// A storage class that does not allow expansion fails the pen and names
// the class; the claim is left untouched. A missing class fails with a
// read message (the class is absent, not disallowed), the same way.
func TestHomeGrowFailsWhenStorageClassDisallows(t *testing.T) {
	run := func(t *testing.T, sc *storagev1.StorageClass, wantMsg string) {
		pen := newPen()
		pen.Spec.DiskSize = "20Gi"
		pvc := persistPVC("10Gi", "10Gi", "mayastor-2")
		var extra []client.Object
		if sc != nil {
			extra = append(extra, sc)
		}
		c := newClient(t, persistGrowObjects(t, pen, pvc, extra...)...)
		reconcileOnce(t, c)
		p := getPen(t, c)
		if p.Status.Phase != v1alpha1.PhaseFailed {
			t.Errorf("phase = %q, want Failed", p.Status.Phase)
		}
		if !strings.Contains(p.Status.Message, wantMsg) {
			t.Errorf("message = %q, want it to contain %q", p.Status.Message, wantMsg)
		}
		got := getPersistPVC(t, c)
		if got.Spec.Resources.Requests.Storage().String() != "10Gi" {
			t.Errorf("pvc size = %s, want unchanged 10Gi", got.Spec.Resources.Requests.Storage())
		}
		if _, ok := got.Annotations[diskExpandAnnotationKey]; ok {
			t.Error("expand stamp set on a failed grow, want none")
		}
	}
	t.Run("allowVolumeExpansion false", func(t *testing.T) {
		run(t, storageClassObj(false), "storage class mayastor-2 does not allow volume expansion")
	})
	t.Run("storage class missing", func(t *testing.T) {
		run(t, nil, "cannot read storage class mayastor-2")
	})
}

// A grow whose capacity does not catch up within five minutes of the
// stamp fails the pen and names the likely cause: the storage class must
// allow volume expansion.
func TestHomeGrowStallFails(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "20Gi"
	pvc := persistPVC("20Gi", "10Gi", "mayastor-2")
	pvc.Annotations = map[string]string{diskExpandAnnotationKey: "2026-11-24T08:00:00Z"}
	c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
	// six minutes after the stamp: past the five-minute stall timeout
	reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 6, 0, 0, time.UTC))
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed after a stalled grow", p.Status.Phase)
	}
	if !strings.Contains(p.Status.Message, "disk expansion stalled") {
		t.Errorf("message = %q, want 'disk expansion stalled'", p.Status.Message)
	}
	if !strings.Contains(p.Status.Message, "mayastor-2") {
		t.Errorf("message = %q, want the storage class named", p.Status.Message)
	}
}

// A stalled grow on a claim without a StorageClassName names the cluster
// default instead.
func TestHomeGrowStallFailsWithDefaultStorageClass(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "20Gi"
	pvc := persistPVC("20Gi", "10Gi", "")
	pvc.Annotations = map[string]string{diskExpandAnnotationKey: "2026-11-24T08:00:00Z"}
	c := newClient(t, persistGrowObjects(t, pen, pvc)...)
	reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 6, 0, 0, time.UTC))
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed after a stalled grow", p.Status.Phase)
	}
	if !strings.Contains(p.Status.Message, "disk expansion stalled") {
		t.Errorf("message = %q, want 'disk expansion stalled'", p.Status.Message)
	}
	if !strings.Contains(p.Status.Message, "default storage class") {
		t.Errorf("message = %q, want the default storage class named", p.Status.Message)
	}
}

// A fresh stamp within the timeout leaves the claim untouched and keeps
// the grow message (no patch on every pass).
func TestHomeGrowInFlightWaitsWithoutPatch(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "20Gi"
	pvc := persistPVC("20Gi", "10Gi", "mayastor-2")
	pvc.Annotations = map[string]string{diskExpandAnnotationKey: "2026-11-24T08:00:00Z"}
	c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
	before := getPersistPVC(t, c)
	reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 2, 0, 0, time.UTC))
	got := getPersistPVC(t, c)
	if got.ResourceVersion != before.ResourceVersion {
		t.Errorf("pvc updated during the grow: resourceVersion %q, want %q", got.ResourceVersion, before.ResourceVersion)
	}
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseReady || !p.Status.Ready {
		t.Errorf("phase = %q ready = %v, want Ready/true while the grow is in flight", p.Status.Phase, p.Status.Ready)
	}
	if p.Status.Message != "growing disk to 20Gi" {
		t.Errorf("message = %q, want %q", p.Status.Message, "growing disk to 20Gi")
	}
}

// The capacity reaching the desired size removes the stamp and returns
// the pen to the plain ready message.
func TestHomeGrowCompleteClearsAnnotation(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "20Gi"
	pvc := persistPVC("20Gi", "20Gi", "mayastor-2")
	pvc.Annotations = map[string]string{diskExpandAnnotationKey: "2026-11-24T08:00:00Z"}
	c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
	reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 1, 0, 0, time.UTC))
	got := getPersistPVC(t, c)
	if _, ok := got.Annotations[diskExpandAnnotationKey]; ok {
		t.Error("expand stamp still set after the grow completed")
	}
	if got.Spec.Resources.Requests.Storage().String() != "20Gi" {
		t.Errorf("pvc size = %s, want 20Gi", got.Spec.Resources.Requests.Storage())
	}
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseReady || !p.Status.Ready {
		t.Errorf("phase = %q ready = %v, want Ready/true", p.Status.Phase, p.Status.Ready)
	}
	if p.Status.Message != "ready" {
		t.Errorf("message = %q, want 'ready' (grow finished)", p.Status.Message)
	}
}

// An unchanged size does not touch the claim: no patch, no annotation.
func TestHomeUnchangedSizeIsNoOp(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "10Gi"
	pvc := persistPVC("10Gi", "10Gi", "mayastor-2")
	c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
	before := getPersistPVC(t, c)
	reconcileOnce(t, c)
	got := getPersistPVC(t, c)
	if got.ResourceVersion != before.ResourceVersion {
		t.Errorf("pvc updated on unchanged size: resourceVersion %q, want %q", got.ResourceVersion, before.ResourceVersion)
	}
	if _, ok := got.Annotations[diskExpandAnnotationKey]; ok {
		t.Error("expand stamp set on unchanged size, want none")
	}
}

// A claim whose spec reached the desired size but whose capacity is
// still empty is not done: it is still in flight. A fresh stamp waits
// (the stamp is kept, no re-stamp), and a stamp past the five-minute
// timeout fails. Without the wait, a grow that never provisions loses
// the stamp and the stall safety net with it.
func TestHomeGrowZeroCapacityWaitsAndStalls(t *testing.T) {
	t.Run("fresh stamp keeps waiting", func(t *testing.T) {
		pen := newPen()
		pen.Spec.DiskSize = "20Gi"
		pvc := persistPVC("20Gi", "", "mayastor-2") // capacity empty: not provisioned yet
		pvc.Status.Phase = corev1.ClaimBound
		pvc.Annotations = map[string]string{diskExpandAnnotationKey: "2026-11-24T08:00:00Z"}
		c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
		before := getPersistPVC(t, c)
		reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 2, 0, 0, time.UTC))
		got := getPersistPVC(t, c)
		if got.ResourceVersion != before.ResourceVersion {
			t.Errorf("pvc updated while waiting: resourceVersion %q, want %q", got.ResourceVersion, before.ResourceVersion)
		}
		if got.Annotations[diskExpandAnnotationKey] != "2026-11-24T08:00:00Z" {
			t.Errorf("expand stamp = %q, want kept 2026-11-24T08:00:00Z", got.Annotations[diskExpandAnnotationKey])
		}
		p := getPen(t, c)
		if p.Status.Phase != v1alpha1.PhaseReady || !p.Status.Ready {
			t.Errorf("phase = %q ready = %v, want Ready/true while the grow is in flight", p.Status.Phase, p.Status.Ready)
		}
		if p.Status.Message != "growing disk to 20Gi" {
			t.Errorf("message = %q, want %q", p.Status.Message, "growing disk to 20Gi")
		}
	})
	t.Run("stale stamp fails", func(t *testing.T) {
		pen := newPen()
		pen.Spec.DiskSize = "20Gi"
		// capacity empty: the grow is bound but never provisioned
		pvc := persistPVC("20Gi", "", "mayastor-2")
		pvc.Status.Phase = corev1.ClaimBound
		pvc.Annotations = map[string]string{diskExpandAnnotationKey: "2026-11-24T08:00:00Z"}
		c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
		// six minutes after the stamp: past the five-minute stall timeout
		reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 6, 0, 0, time.UTC))
		p := getPen(t, c)
		if p.Status.Phase != v1alpha1.PhaseFailed {
			t.Errorf("phase = %q, want Failed after a stalled grow", p.Status.Phase)
		}
		if !strings.Contains(p.Status.Message, "disk expansion stalled") {
			t.Errorf("message = %q, want 'disk expansion stalled'", p.Status.Message)
		}
		if !strings.Contains(p.Status.Message, "mayastor-2") {
			t.Errorf("message = %q, want the storage class named", p.Status.Message)
		}
	})
}

// A claim without a StorageClassName binds to the cluster default, which
// the operator cannot read (get only, no list). The grow proceeds and the
// stall timeout stays the safety net.
func TestHomeGrowWithoutStorageClassSkipsCheck(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "20Gi"
	pvc := persistPVC("10Gi", "10Gi", "") // no StorageClass object registered: a read would fail
	c := newClient(t, persistGrowObjects(t, pen, pvc)...)
	reconcileOnce(t, c)
	p := getPen(t, c)
	if p.Status.Phase != v1alpha1.PhaseReady || !p.Status.Ready {
		t.Errorf("phase = %q ready = %v, want Ready/true (no storage class read for the default)", p.Status.Phase, p.Status.Ready)
	}
	got := getPersistPVC(t, c)
	if got.Spec.Resources.Requests.Storage().String() != "20Gi" {
		t.Errorf("pvc size = %s, want 20Gi", got.Spec.Resources.Requests.Storage())
	}
	if got.Annotations[diskExpandAnnotationKey] == "" {
		t.Error("expand stamp not set")
	}
}

// A claim that is not provisioned yet (no capacity) compares against the
// spec request, so a resize before provisioning still grows.
func TestHomeGrowUsesSpecSizeWhenCapacityEmpty(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "20Gi"
	pvc := persistPVC("10Gi", "", "mayastor-2")
	pvc.Status.Phase = corev1.ClaimBound
	c := newClient(t, persistGrowObjects(t, pen, pvc, storageClassObj(true))...)
	reconcileOnce(t, c)
	got := getPersistPVC(t, c)
	if got.Spec.Resources.Requests.Storage().String() != "20Gi" {
		t.Errorf("pvc size = %s, want 20Gi", got.Spec.Resources.Requests.Storage())
	}
	if got.Annotations[diskExpandAnnotationKey] == "" {
		t.Error("expand stamp not set")
	}
}

// --- Credentials annotation ---

// credentialsAnnotationKey is the annotation that names the pen's
// credentials Secret. The test pins the literal key, not the production
// constant, so a rename cannot drift from the wire value.
const credentialsAnnotationKey = "pens.pipen.dev/credentials"

// storedCredentialsVolume returns the dev-credentials volume of the
// stored podTemplate, or nil when the template has no such volume.
func storedCredentialsVolume(sb *v1beta1.Sandbox) *corev1.Volume {
	for i := range sb.Spec.PodTemplate.Spec.Volumes {
		if sb.Spec.PodTemplate.Spec.Volumes[i].Name == "dev-credentials" {
			return &sb.Spec.PodTemplate.Spec.Volumes[i]
		}
	}
	return nil
}

// storedCredentialsMount returns the dev-credentials mount of the env
// container, or nil when the container has no such mount.
func storedCredentialsMount(sb *v1beta1.Sandbox) *corev1.VolumeMount {
	for i := range sb.Spec.PodTemplate.Spec.Containers {
		ctr := &sb.Spec.PodTemplate.Spec.Containers[i]
		if ctr.Name != "env" {
			continue
		}
		for j := range ctr.VolumeMounts {
			if ctr.VolumeMounts[j].Name == "dev-credentials" {
				return &ctr.VolumeMounts[j]
			}
		}
	}
	return nil
}

// sandboxWithCredentials is a running sandbox whose env container matches
// the explicit cpu and memory the pen pins, plus the stored
// dev-credentials volume and mount when secret is nonempty.
func sandboxWithCredentials(ttl string, shutdownTime *metav1.Time, secret string) *v1beta1.Sandbox {
	sb := sandboxWithEnvResources(ttl, shutdownTime, "4", "8Gi", "20Gi")
	if secret == "" {
		return sb
	}
	optional := true
	sb.Spec.PodTemplate.Spec.Volumes = append(sb.Spec.PodTemplate.Spec.Volumes, corev1.Volume{
		Name: "dev-credentials",
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: secret, Optional: &optional},
		},
	})
	sb.Spec.PodTemplate.Spec.Containers[0].VolumeMounts = append(sb.Spec.PodTemplate.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name: "dev-credentials", MountPath: "/run/pipen/credentials", ReadOnly: true,
	})
	return sb
}

// A new pen with the credentials annotation gets a dev-credentials
// Secret volume (all keys, optional, no item list) and a read-only mount
// at /run/pipen/credentials. A pen without the annotation gets neither.
func TestCredentialsAnnotationOnNewSandbox(t *testing.T) {
	for _, tc := range []struct {
		name   string
		secret string // "" means no annotation
	}{
		{name: "with annotation", secret: "model-keys"},
		{name: "without annotation", secret: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pen := newPen()
			if tc.secret != "" {
				pen.Annotations = map[string]string{credentialsAnnotationKey: tc.secret}
			}
			objs := append([]client.Object{ownedNS(t, devNS), pen}, devObjects(devNS)...)
			c := newClient(t, objs...)
			reconcileOnce(t, c)
			sb := getSandbox(t, c)
			v := storedCredentialsVolume(sb)
			m := storedCredentialsMount(sb)
			if tc.secret == "" {
				if v != nil {
					t.Errorf("dev-credentials volume = %+v, want none", v)
				}
				if m != nil {
					t.Errorf("dev-credentials mount = %+v, want none", m)
				}
				return
			}
			if v == nil || v.Secret == nil {
				t.Fatalf("dev-credentials volume = %+v, want a Secret volume", v)
			}
			if v.Secret.SecretName != tc.secret {
				t.Errorf("secret name = %q, want %q", v.Secret.SecretName, tc.secret)
			}
			if v.Secret.Items != nil {
				t.Errorf("items = %+v, want none (all keys)", v.Secret.Items)
			}
			if v.Secret.Optional == nil || !*v.Secret.Optional {
				t.Errorf("optional = %v, want true", v.Secret.Optional)
			}
			if m == nil {
				t.Fatalf("dev-credentials mount = %+v, want one", m)
			}
			if m.MountPath != "/run/pipen/credentials" {
				t.Errorf("mountPath = %q, want /run/pipen/credentials", m.MountPath)
			}
			if !m.ReadOnly {
				t.Error("readOnly = false, want true")
			}
		})
	}
}

// A credentials annotation added, removed, or renamed on an existing pen
// patches the stored podTemplate (volume and mount follow) and moves an
// unpaused pen to Suspended: the same suspend cycle a resource resize
// uses. The pod goes and comes back from the new template.
func TestCredentialsAnnotationConvergesStoredTemplate(t *testing.T) {
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	for _, tc := range []struct {
		name   string
		pen    string // the annotation value; "" means no annotation
		stored string // the stored volume secret; "" means no volume
		want   string // the volume secret after; "" means no volume
	}{
		{name: "annotation added", pen: "model-keys", stored: "", want: "model-keys"},
		{name: "annotation removed", pen: "", stored: "model-keys", want: ""},
		{name: "annotation renamed", pen: "rotated-keys", stored: "model-keys", want: "rotated-keys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pen := newPen()
			pen.Spec.CPU = "4"
			pen.Spec.Memory = "8Gi"
			pen.Spec.TTL = "1h"
			if tc.pen != "" {
				pen.Annotations = map[string]string{credentialsAnnotationKey: tc.pen}
			}
			sb := sandboxWithCredentials("1h", &oldTime, tc.stored)
			objs := append([]client.Object{ownedNS(t, devNS), pen, sb}, devObjects(devNS)...)
			c := newClient(t, objs...)
			reconcileOnceWith(t, c, devNS, testConfig())
			got := getSandbox(t, c)
			v := storedCredentialsVolume(got)
			m := storedCredentialsMount(got)
			if tc.want == "" {
				if v != nil {
					t.Errorf("dev-credentials volume = %+v, want gone", v)
				}
				if m != nil {
					t.Errorf("dev-credentials mount = %+v, want gone", m)
				}
			} else {
				if v == nil || v.Secret == nil || v.Secret.SecretName != tc.want {
					t.Errorf("dev-credentials volume = %+v, want Secret %q", v, tc.want)
				}
				if m == nil || m.MountPath != "/run/pipen/credentials" || !m.ReadOnly {
					t.Errorf("dev-credentials mount = %+v, want read-only at /run/pipen/credentials", m)
				}
			}
			if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
				t.Errorf("operatingMode = %q, want Suspended (suspend cycle)", got.Spec.OperatingMode)
			}
		})
	}
}

// An unchanged credentials annotation must not touch the sandbox: no
// patch, no suspend.
func TestCredentialsUnchangedAnnotationIsNoOp(t *testing.T) {
	pen := newPen()
	pen.Spec.CPU = "4"
	pen.Spec.Memory = "8Gi"
	pen.Spec.TTL = "1h"
	pen.Annotations = map[string]string{credentialsAnnotationKey: "model-keys"}
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sb := sandboxWithCredentials("1h", &oldTime, "model-keys")
	objs := append([]client.Object{ownedNS(t, devNS), pen, sb}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	if got.ResourceVersion != sb.ResourceVersion {
		t.Errorf("sandbox updated on unchanged annotation: resourceVersion %q, want %q", got.ResourceVersion, sb.ResourceVersion)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running (no mode change)", got.Spec.OperatingMode)
	}
}

// The flip side of the convergence cycle: an unpaused pen, a Suspended
// sandbox whose pod is gone, and a stored template that carries
// dev-credentials. The reconcile flips the sandbox back to Running,
// keeps the volume, and requeues so the pen observes the flip.
func TestCredentialsSuspendCycleFlipsToRunning(t *testing.T) {
	pen := newPen()
	pen.Spec.CPU = "4"
	pen.Spec.Memory = "8Gi"
	pen.Spec.TTL = "1h"
	pen.Annotations = map[string]string{credentialsAnnotationKey: "model-keys"}
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	sb := suspendedSandboxWithTTL("1h", &oldTime)
	sb.Spec.PodTemplate.Spec.Containers = []corev1.Container{{
		Name:      "env",
		Resources: containerResources("4", "8Gi", "20Gi"),
		VolumeMounts: []corev1.VolumeMount{{
			Name: "dev-credentials", MountPath: "/run/pipen/credentials", ReadOnly: true,
		}},
	}}
	optional := true
	sb.Spec.PodTemplate.Spec.Volumes = []corev1.Volume{{
		Name: "dev-credentials",
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: "model-keys", Optional: &optional},
		},
	}}
	objs := append([]client.Object{ownedNS(t, devNS), pen, sb}, devObjects(devNS)...)
	c := newClient(t, objs...)
	res := reconcileOnceAt(t, c, devNS, testConfig(), time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC))
	got := getSandbox(t, c)
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeRunning {
		t.Errorf("operatingMode = %q, want Running after the flip", got.Spec.OperatingMode)
	}
	v := storedCredentialsVolume(got)
	if v == nil || v.Secret == nil || v.Secret.SecretName != "model-keys" {
		t.Errorf("dev-credentials volume = %+v, want kept with Secret model-keys", v)
	}
	if res.RequeueAfter != requeueCreating {
		t.Errorf("RequeueAfter = %v, want %v so the flip is observed", res.RequeueAfter, requeueCreating)
	}
}

// A paused pen with a changed credentials annotation gets the podTemplate
// patch only: the stored volume and mount follow the annotation, the
// sandbox keeps its current Suspended mode, and the pen spec is untouched.
// The change takes effect when the pen resumes. This is the credentials
// twin of TestReconcilePausedPenGetsTemplateWithoutModeChange.
func TestCredentialsPausedPenGetsTemplateWithoutModeChange(t *testing.T) {
	pen := newPen()
	pen.Spec.Paused = true
	pen.Spec.CPU = "4"
	pen.Spec.Memory = "8Gi"
	pen.Spec.TTL = "1h"
	pen.Annotations = map[string]string{credentialsAnnotationKey: "model-keys"}
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithCredentials("1h", &oldTime, "")
	sandbox.Spec.OperatingMode = v1beta1.SandboxOperatingModeSuspended
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	v := storedCredentialsVolume(got)
	if v == nil || v.Secret == nil || v.Secret.SecretName != "model-keys" {
		t.Errorf("dev-credentials volume = %+v, want Secret model-keys", v)
	}
	m := storedCredentialsMount(got)
	if m == nil || m.MountPath != "/run/pipen/credentials" || !m.ReadOnly {
		t.Errorf("dev-credentials mount = %+v, want read-only at /run/pipen/credentials", m)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended (no mode change for a paused pen)", got.Spec.OperatingMode)
	}
	if p := getPen(t, c); p.Spec != pen.Spec {
		t.Errorf("pen spec = %+v, want unchanged %+v", p.Spec, pen.Spec)
	}
}

// A resource resize and a credentials annotation change in the same
// reconcile land in one stored template and one suspend: both the new
// resources and the new credentials volume are present after the pass,
// the sandbox is Suspended, and a second pass is a no-op. This pins the
// single-Update, no-oscillation behavior of the shared convergence path.
func TestCredentialsAndResourcesDivergeInOneReconcile(t *testing.T) {
	pen := newPen()
	pen.Spec.CPU = "4"
	pen.Spec.Memory = "8Gi"
	pen.Spec.TTL = "1h"
	pen.Annotations = map[string]string{credentialsAnnotationKey: "model-keys"}
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "2", "4Gi", "20Gi")
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox, terminatingPod()}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	got := getSandbox(t, c)
	ctr := got.Spec.PodTemplate.Spec.Containers[0]
	if ctr.Resources.Requests.Cpu().String() != "4" || ctr.Resources.Limits.Cpu().String() != "4" {
		t.Errorf("cpu req/lim = %v/%v, want 4/4", ctr.Resources.Requests[corev1.ResourceCPU], ctr.Resources.Limits[corev1.ResourceCPU])
	}
	if ctr.Resources.Requests.Memory().String() != "8Gi" || ctr.Resources.Limits.Memory().String() != "8Gi" {
		t.Errorf("memory req/lim = %v/%v, want 8Gi/8Gi", ctr.Resources.Requests[corev1.ResourceMemory], ctr.Resources.Limits[corev1.ResourceMemory])
	}
	v := storedCredentialsVolume(got)
	if v == nil || v.Secret == nil || v.Secret.SecretName != "model-keys" {
		t.Errorf("dev-credentials volume = %+v, want Secret model-keys", v)
	}
	m := storedCredentialsMount(got)
	if m == nil || m.MountPath != "/run/pipen/credentials" || !m.ReadOnly {
		t.Errorf("dev-credentials mount = %+v, want read-only at /run/pipen/credentials", m)
	}
	if got.Spec.OperatingMode != v1beta1.SandboxOperatingModeSuspended {
		t.Errorf("operatingMode = %q, want Suspended (one suspend cycle)", got.Spec.OperatingMode)
	}
	reconcileOnceWith(t, c, devNS, testConfig())
	again := getSandbox(t, c)
	if again.ResourceVersion != got.ResourceVersion {
		t.Errorf("sandbox updated on second pass: resourceVersion %q, want %q", again.ResourceVersion, got.ResourceVersion)
	}
}

// --- Review fixes: legacy templates and unbound claims ---

// legacyTemplateSandbox builds a sandbox stored by the pre-block-disk
// operator: an env container with the Filesystem -home volume and no
// persist volume or device.
func legacyTemplateSandbox(ttl string, shutdownTime *metav1.Time) *v1beta1.Sandbox {
	sb := sandboxWithTTL(ttl, shutdownTime)
	sb.Spec.PodTemplate.Spec = corev1.PodSpec{
		Containers: []corev1.Container{{
			Name:         "env",
			VolumeMounts: []corev1.VolumeMount{{Name: "home", MountPath: "/home"}},
		}},
		Volumes: []corev1.Volume{{
			Name: "home",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: penName + "-home",
				},
			},
		}},
	}
	return sb
}

// TestReconcileLegacyTemplateDoesNotCreatePersistPVC: a sandbox stored by
// the pre-block-disk operator keeps its old template, and the operator
// provisions no -persist PVC for it. The pen keeps running on the old
// home PVC until the user recreates it.
func TestReconcileLegacyTemplateDoesNotCreatePersistPVC(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := legacyTemplateSandbox("1h", &oldTime)
	objs := append([]client.Object{ownedNS(t, devNS), pen, sandbox}, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	pvc := &corev1.PersistentVolumeClaim{}
	err := c.Get(context.Background(), types.NamespacedName{Name: penName + "-persist", Namespace: devNS}, pvc)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("-persist PVC created for a legacy-template pen: %v", err)
	}
	got := getSandbox(t, c)
	for _, vol := range got.Spec.PodTemplate.Spec.Volumes {
		if vol.Name == "persist" {
			t.Error("persist volume added to the legacy template")
		}
	}
}

// TestReconcileUnboundPersistPVCNamesTheClaim: an unbound -persist PVC
// older than the provisioning grace keeps the stuck wording: the pen
// stays Creating and the status message names the claim. A
// Block-incapable storage class leaves the claim Pending forever, so the
// user needs the name to find it.
func TestReconcileUnboundPersistPVCNamesTheClaim(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	pvc := persistPVC("10Gi", "", "mayastor-2")
	pvc.Status.Phase = corev1.ClaimPending
	// Older than the provisioning grace: the stuck wording, not the
	// transient one.
	pvc.CreationTimestamp = metav1.NewTime(time.Date(2026, 11, 24, 7, 0, 0, 0, time.UTC))
	objs := []client.Object{ownedNS(t, devNS), pen, sandbox, pvc, storageClassObj(true), svcWithIngress("", "")}
	objs = append(objs, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	gotPen := getPen(t, c)
	if gotPen.Status.Phase != v1alpha1.PhaseCreating {
		t.Errorf("phase = %q, want Creating", gotPen.Status.Phase)
	}
	if !strings.Contains(gotPen.Status.Message, penName+"-persist") ||
		!strings.Contains(gotPen.Status.Message, "not bound") {
		t.Errorf("message = %q, want it to name the unbound -persist PVC", gotPen.Status.Message)
	}
	if gotPen.Status.ShutdownAt == nil {
		t.Error("shutdownAt not mirrored while the PVC is not bound (the CLI renders the TTL from it)")
	}
}

// TestReconcileUnboundPersistPVCProvisioningWithinGrace: an unbound
// -persist PVC created within the provisioning grace is the normal
// window while the storage class creates the block volume, not a stuck
// claim. The pen stays Creating and the status says the PVC is
// provisioning, without the stuck wording.
func TestReconcileUnboundPersistPVCProvisioningWithinGrace(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	pvc := persistPVC("10Gi", "", "mayastor-2")
	pvc.Status.Phase = corev1.ClaimPending
	// 59s before the fixed reconcile time: one second inside the grace.
	pvc.CreationTimestamp = metav1.NewTime(time.Date(2026, 11, 24, 7, 59, 1, 0, time.UTC))
	objs := []client.Object{ownedNS(t, devNS), pen, sandbox, pvc, storageClassObj(true), svcWithIngress("", "")}
	objs = append(objs, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	gotPen := getPen(t, c)
	if gotPen.Status.Phase != v1alpha1.PhaseCreating {
		t.Errorf("phase = %q, want Creating", gotPen.Status.Phase)
	}
	if !strings.Contains(gotPen.Status.Message, penName+"-persist") ||
		!strings.Contains(gotPen.Status.Message, "provisioning") {
		t.Errorf("message = %q, want it to say the PVC is provisioning", gotPen.Status.Message)
	}
	if strings.Contains(gotPen.Status.Message, "not bound") {
		t.Errorf("message = %q, want no stuck wording within the grace", gotPen.Status.Message)
	}
	if gotPen.Status.ShutdownAt == nil {
		t.Error("shutdownAt not mirrored while the PVC is provisioning")
	}
}

// TestReconcileUnboundPersistPVCPastGraceByOneSecond: an unbound
// -persist PVC one second past the provisioning grace is already
// stuck. The pen stays Creating and the status keeps the stuck
// wording: it names the claim and points at its events. Together with
// the within-grace case one second on the other side, it pins the
// 60s boundary.
func TestReconcileUnboundPersistPVCPastGraceByOneSecond(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	pvc := persistPVC("10Gi", "", "mayastor-2")
	pvc.Status.Phase = corev1.ClaimPending
	// 61s before the fixed reconcile time: one second past the grace.
	pvc.CreationTimestamp = metav1.NewTime(time.Date(2026, 11, 24, 7, 58, 59, 0, time.UTC))
	objs := []client.Object{ownedNS(t, devNS), pen, sandbox, pvc, storageClassObj(true), svcWithIngress("", "")}
	objs = append(objs, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	gotPen := getPen(t, c)
	if gotPen.Status.Phase != v1alpha1.PhaseCreating {
		t.Errorf("phase = %q, want Creating", gotPen.Status.Phase)
	}
	if !strings.Contains(gotPen.Status.Message, penName+"-persist") ||
		!strings.Contains(gotPen.Status.Message, "not bound") ||
		!strings.Contains(gotPen.Status.Message, "check its events") {
		t.Errorf("message = %q, want the stuck wording naming the claim and its events", gotPen.Status.Message)
	}
	if gotPen.Status.ShutdownAt == nil {
		t.Error("shutdownAt not mirrored while the PVC is stuck")
	}
}

// TestReconcileUnboundPersistPVCStuckPastGrace: an unbound -persist PVC
// older than the provisioning grace is stuck. The pen stays Creating and
// the status keeps the stuck wording: it names the claim and points at
// its events.
func TestReconcileUnboundPersistPVCStuckPastGrace(t *testing.T) {
	pen := newPen()
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	pvc := persistPVC("10Gi", "", "mayastor-2")
	pvc.Status.Phase = corev1.ClaimPending
	// 2h before the fixed reconcile time: past the grace.
	pvc.CreationTimestamp = metav1.NewTime(time.Date(2026, 11, 24, 6, 0, 0, 0, time.UTC))
	objs := []client.Object{ownedNS(t, devNS), pen, sandbox, pvc, storageClassObj(true), svcWithIngress("", "")}
	objs = append(objs, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	gotPen := getPen(t, c)
	if gotPen.Status.Phase != v1alpha1.PhaseCreating {
		t.Errorf("phase = %q, want Creating", gotPen.Status.Phase)
	}
	if !strings.Contains(gotPen.Status.Message, penName+"-persist") ||
		!strings.Contains(gotPen.Status.Message, "not bound") ||
		!strings.Contains(gotPen.Status.Message, "check its events") {
		t.Errorf("message = %q, want the stuck wording naming the claim and its events", gotPen.Status.Message)
	}
}

// TestDiskGrowRefusesAnUnboundClaim: resizing the disk while the -persist
// PVC is not bound fails the pen with a message that names the cause,
// instead of stamping a grow that can never finish.
func TestDiskGrowRefusesAnUnboundClaim(t *testing.T) {
	pen := newPen()
	pen.Spec.DiskSize = "20Gi"
	pen.Spec.TTL = "1h"
	oldTime := metav1.NewTime(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sandbox := sandboxWithEnvResources("1h", &oldTime, "4", "8Gi", "20Gi")
	pvc := persistPVC("10Gi", "", "mayastor-2")
	pvc.Status.Phase = corev1.ClaimPending
	objs := []client.Object{ownedNS(t, devNS), pen, sandbox, pvc, storageClassObj(true), svcWithIngress("", "")}
	objs = append(objs, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	gotPen := getPen(t, c)
	if gotPen.Status.Phase != v1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed", gotPen.Status.Phase)
	}
	if !strings.Contains(gotPen.Status.Message, "not bound") {
		t.Errorf("message = %q, want it to say the PVC is not bound", gotPen.Status.Message)
	}
	if got := getPersistPVC(t, c); got.Annotations[diskExpandAnnotationKey] != "" {
		t.Errorf("expand stamp set on an unbound claim: %q", got.Annotations[diskExpandAnnotationKey])
	}
}

// TestPausedPenWithUnboundPVCStillReportsSuspended: the unbound-PVC
// status must not mask the pause state. A paused pen whose -persist PVC
// never binds reports Suspended from the sandbox condition, not
// Creating.
func TestPausedPenWithUnboundPVCStillReportsSuspended(t *testing.T) {
	pen := newPen()
	pen.Spec.Paused = true
	sb := suspendedSandbox()
	pvc := persistPVC("10Gi", "", "mayastor-2")
	pvc.Status.Phase = corev1.ClaimPending
	objs := []client.Object{ownedNS(t, devNS), pen, sb, pvc, storageClassObj(true), svcWithIngress("", "")}
	objs = append(objs, devObjects(devNS)...)
	c := newClient(t, objs...)
	reconcileOnceWith(t, c, devNS, testConfig())
	gotPen := getPen(t, c)
	if gotPen.Status.Phase != v1alpha1.PhaseSuspended {
		t.Errorf("phase = %q, want Suspended", gotPen.Status.Phase)
	}
	if strings.Contains(gotPen.Status.Message, "not bound") {
		t.Errorf("message = %q, want the suspended message, not the unbound-PVC one", gotPen.Status.Message)
	}
}
