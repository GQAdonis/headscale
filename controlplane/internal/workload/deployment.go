package workload

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
)

const (
	volumeConfig = "config"
	volumeData   = "data"
	volumeRun    = "run"
	volumeTmp    = "tmp"
	volumeSignIn = "signin"

	healthPath = "/health"

	configFileMode int32 = 0o444
	// secretFileMode lets only the pod's group (fsGroup) read the file.
	secretFileMode int32 = 0o440
)

// HeadscaleBinary is the command run in the container and by the exec
// bootstrap. The official image has it on PATH (/ko-app).
const HeadscaleBinary = "headscale"

// Deployment runs one headscale replica with the Recreate strategy, so two
// pods never share the PVC or the noise key. The pod satisfies the
// restricted Pod Security profile: non-root, no privilege escalation, all
// capabilities dropped, RuntimeDefault seccomp and a read-only root
// filesystem (writable state is only the PVC, the socket emptyDir and /tmp).
//
// Probes: readiness uses headscale's /health, which also checks the
// database, so a tenant whose database is down stops receiving traffic.
// Liveness only checks that the HTTP listener accepts connections, so a
// database outage does not turn into a restart loop. startup allows for
// database migrations on first start or upgrade.
//
// A suspended tenant (Params.Suspended) gets 0 replicas and nothing else
// changes, so the pod template, and the rollout it would trigger, is the
// same on resume.
func Deployment(p Params) *appsv1.Deployment {
	labels := PodLabels(p.Tenant)

	return &appsv1.Deployment{
		ObjectMeta: objectMeta(DeploymentName, p),
		Spec: appsv1.DeploymentSpec{
			Replicas:             ptr.To(replicas(p)),
			RevisionHistoryLimit: ptr.To[int32](3), //nolint:mnd // a few revisions for rollback.
			Selector:             &metav1.LabelSelector{MatchLabels: SelectorLabels(p.Tenant)},
			Strategy:             appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      labels,
					Annotations: podAnnotations(p),
				},
				Spec: podSpec(p),
			},
		},
	}
}

// replicas is 0 for a suspended tenant and 1 otherwise: one replica is the
// most the Recreate strategy and the single PVC allow.
func replicas(p Params) int32 {
	if p.Suspended {
		return 0
	}

	return 1
}

// podAnnotations roll the pod when something it reads only at start changes.
func podAnnotations(p Params) map[string]string {
	out := map[string]string{AnnotationConfigHash: p.Rendered.Hash()}

	if s := p.SignInSecret; s != nil {
		out[AnnotationSignInSecretVersion] = s.Version

		if s.RestartedAt != "" {
			out[AnnotationSignInRestartedAt] = s.RestartedAt
		}
	}

	return out
}

func podSpec(p Params) corev1.PodSpec {
	spec := basePodSpec(p)
	if p.SignInSecret == nil {
		return spec
	}

	spec.Volumes = append(spec.Volumes, corev1.Volume{
		Name: volumeSignIn,
		VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName:  SignInActiveSecretName,
			DefaultMode: ptr.To(secretFileMode),
		}},
	})
	spec.Containers[0].VolumeMounts = append(spec.Containers[0].VolumeMounts,
		corev1.VolumeMount{Name: volumeSignIn, MountPath: hsconfig.SignInSecretDir, ReadOnly: true})

	return spec
}

func basePodSpec(p Params) corev1.PodSpec {
	return corev1.PodSpec{
		// headscale never talks to the Kubernetes API.
		AutomountServiceAccountToken: ptr.To(false),
		// Service links would inject HEADSCALE_SERVICE_HOST, HEADSCALE_PORT
		// and similar variables (the Service is named headscale), which
		// headscale's viper reads as configuration keys.
		EnableServiceLinks: ptr.To(false),
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot:        ptr.To(true),
			RunAsUser:           ptr.To(runAsID),
			RunAsGroup:          ptr.To(runAsID),
			FSGroup:             ptr.To(fsGroupID),
			FSGroupChangePolicy: ptr.To(corev1.FSGroupChangeOnRootMismatch),
			SeccompProfile:      &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		TerminationGracePeriodSeconds: ptr.To[int64](30), //nolint:mnd // drain client sessions.
		Containers:                    []corev1.Container{container(p)},
		Volumes: []corev1.Volume{
			{
				Name: volumeConfig,
				VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: ConfigMapName},
					DefaultMode:          ptr.To(configFileMode),
				}},
			},
			{
				Name: volumeData,
				VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: PVCName,
				}},
			},
			{
				Name:         volumeRun,
				VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}},
			},
			{
				Name: volumeTmp,
				VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
					SizeLimit: ptr.To(resource.MustParse("64Mi")),
				}},
			},
		},
	}
}

func container(p Params) corev1.Container {
	return corev1.Container{
		Name:            ContainerName,
		Image:           p.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command:         []string{HeadscaleBinary},
		Args:            []string{"serve"},
		// Database settings and the password, as HEADSCALE_DATABASE_*.
		EnvFrom: []corev1.EnvFromSource{{
			SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: p.DatabaseSecretName}},
		}},
		Ports: []corev1.ContainerPort{
			{Name: PortNameHTTP, ContainerPort: hsconfig.HTTPPort, Protocol: corev1.ProtocolTCP},
			{Name: PortNameMetrics, ContainerPort: hsconfig.MetricsPort, Protocol: corev1.ProtocolTCP},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: volumeConfig, MountPath: hsconfig.ConfigDir, ReadOnly: true},
			{Name: volumeData, MountPath: hsconfig.DataDir},
			{Name: volumeRun, MountPath: hsconfig.SocketDir},
			{Name: volumeTmp, MountPath: "/tmp"},
		},
		StartupProbe: &corev1.Probe{
			ProbeHandler:     httpGetHealth(),
			PeriodSeconds:    5,  //nolint:mnd // probe tuning.
			FailureThreshold: 60, //nolint:mnd // up to 5 minutes for migrations.
		},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler:     httpGetHealth(),
			PeriodSeconds:    10, //nolint:mnd // probe tuning.
			TimeoutSeconds:   3,  //nolint:mnd // probe tuning.
			FailureThreshold: 3,  //nolint:mnd // probe tuning.
		},
		LivenessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{
				Port: intstr.FromString(PortNameHTTP),
			}},
			PeriodSeconds:    20, //nolint:mnd // probe tuning.
			FailureThreshold: 3,  //nolint:mnd // probe tuning.
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("50m"),
				corev1.ResourceMemory: resource.MustParse("64Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("512Mi"),
			},
		},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: ptr.To(false),
			ReadOnlyRootFilesystem:   ptr.To(true),
			RunAsNonRoot:             ptr.To(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
	}
}

func httpGetHealth() corev1.ProbeHandler {
	return corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
		Path: healthPath,
		Port: intstr.FromString(PortNameHTTP),
	}}
}
