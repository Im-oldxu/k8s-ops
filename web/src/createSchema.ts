/*! @license Kubernetes v1.37.0 | Copyright The Kubernetes Authors. | Apache-2.0 | https://github.com/kubernetes/kubernetes/blob/v1.37.0/LICENSE */

// 由 tools/schema/generate.py 从 kube-apiserver 的 OpenAPI v3 生成。
export type Schema = {
  type?: 'object' | 'array' | 'string' | 'number' | 'integer' | 'boolean'
  ref?: string
  properties?: Record<string, Schema>
  required?: string[]
  items?: Schema
  additionalProperties?: Schema
  format?: string
  enum?: string[]
  description?: string
  intOrString?: boolean
  oneOf?: Schema[]
}

// 只解析当前节点。局部 properties 和 description 优先，用返回值枚举可编辑字段、读取提示。
export function resolveSchema(s: Schema): Schema {
  if (!s.ref) return s
  const seen = new Set<string>()
  while (s.ref) {
    const { ref, ...local } = s
    if (!Object.hasOwn(schemas, ref)) throw new Error(`找不到 OpenAPI 模型 ${ref}`)
    if (seen.has(ref)) throw new Error(`OpenAPI 模型引用成环 ${ref}`)
    seen.add(ref)
    const target: Schema = schemas[ref]
    s = Object.keys(local).length ? { ...target, ...local } : target
  }
  return s
}

export const schemaVersion: string = "v1.37.0"

export const schemaSource = {
  "release": "https://github.com/kubernetes/kubernetes/releases/tag/v1.37.0",
  "envtest": "https://github.com/kubernetes-sigs/controller-tools/releases/tag/envtest-v1.37.0",
  "versionedSpecs": "https://github.com/kubernetes/kubernetes/tree/v1.37.0/api/openapi-spec/v3",
  "gitCommit": "f54c212e3a2f75d674b717a9b29052b20b60aefc",
  "discovery": "/openapi/v3",
  "documents": {
    "api/v1": "/openapi/v3/api/v1?hash=8F5F21DFCD465B067ED095B213D5695C2424C01AC732DEC7C1D767B196C545F4AFFE76D518B72E08FD924EE97E72DF1D115C995389B119BBEFCFE9060BF428CF",
    "apis/apps/v1": "/openapi/v3/apis/apps/v1?hash=D9D93953F83C7ECEC5A3BCA62C248FE868C25B4229AFA851964E016FCC38EB417D1D44132C9AFD505FA2689A4DD771836451FA70D415FC03658CB8EC99320524",
    "apis/batch/v1": "/openapi/v3/apis/batch/v1?hash=6ECF97554B79A5393CB394C06F708D82F1A6157A8EE3383303EEA5FDCDB736B6EC5A8DE8859D407A1D9B065EDB4BD584E8EBC9562F9F277AD3FDED2972F2FE93",
    "apis/networking.k8s.io/v1": "/openapi/v3/apis/networking.k8s.io/v1?hash=4EB1C2777DBEA83EB4F59A4FB48CCF88710CA2D30D5A20BBDFC598AB6646513C4391DE0E751B972A16F8DF01F0E8B68F41990368C5AADCF7048ADAB6A63A7543",
    "apis/storage.k8s.io/v1": "/openapi/v3/apis/storage.k8s.io/v1?hash=815EECF507E287AA801DC07D23BCB8A8C5B25C6BCCD68369E292983F88A980304DDAE7D72617BF8C4097E9D0D9485C89E36126FC6A9792FAFB16579F07455740"
  },
  "attribution": {
    "copyright": "Copyright The Kubernetes Authors.",
    "license": "Apache-2.0",
    "licenseURL": "https://github.com/kubernetes/kubernetes/blob/v1.37.0/LICENSE",
    "descriptionLanguage": "en",
    "descriptionMaxLength": 220,
    "modifications": "Selected create fields, restricted metadata by context and excerpted official descriptions.",
    "licenseText": "\n                                 Apache License\n                           Version 2.0, January 2004\n                        http://www.apache.org/licenses/\n\n   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION\n\n   1. Definitions.\n\n      \"License\" shall mean the terms and conditions for use, reproduction,\n      and distribution as defined by Sections 1 through 9 of this document.\n\n      \"Licensor\" shall mean the copyright owner or entity authorized by\n      the copyright owner that is granting the License.\n\n      \"Legal Entity\" shall mean the union of the acting entity and all\n      other entities that control, are controlled by, or are under common\n      control with that entity. For the purposes of this definition,\n      \"control\" means (i) the power, direct or indirect, to cause the\n      direction or management of such entity, whether by contract or\n      otherwise, or (ii) ownership of fifty percent (50%) or more of the\n      outstanding shares, or (iii) beneficial ownership of such entity.\n\n      \"You\" (or \"Your\") shall mean an individual or Legal Entity\n      exercising permissions granted by this License.\n\n      \"Source\" form shall mean the preferred form for making modifications,\n      including but not limited to software source code, documentation\n      source, and configuration files.\n\n      \"Object\" form shall mean any form resulting from mechanical\n      transformation or translation of a Source form, including but\n      not limited to compiled object code, generated documentation,\n      and conversions to other media types.\n\n      \"Work\" shall mean the work of authorship, whether in Source or\n      Object form, made available under the License, as indicated by a\n      copyright notice that is included in or attached to the work\n      (an example is provided in the Appendix below).\n\n      \"Derivative Works\" shall mean any work, whether in Source or Object\n      form, that is based on (or derived from) the Work and for which the\n      editorial revisions, annotations, elaborations, or other modifications\n      represent, as a whole, an original work of authorship. For the purposes\n      of this License, Derivative Works shall not include works that remain\n      separable from, or merely link (or bind by name) to the interfaces of,\n      the Work and Derivative Works thereof.\n\n      \"Contribution\" shall mean any work of authorship, including\n      the original version of the Work and any modifications or additions\n      to that Work or Derivative Works thereof, that is intentionally\n      submitted to Licensor for inclusion in the Work by the copyright owner\n      or by an individual or Legal Entity authorized to submit on behalf of\n      the copyright owner. For the purposes of this definition, \"submitted\"\n      means any form of electronic, verbal, or written communication sent\n      to the Licensor or its representatives, including but not limited to\n      communication on electronic mailing lists, source code control systems,\n      and issue tracking systems that are managed by, or on behalf of, the\n      Licensor for the purpose of discussing and improving the Work, but\n      excluding communication that is conspicuously marked or otherwise\n      designated in writing by the copyright owner as \"Not a Contribution.\"\n\n      \"Contributor\" shall mean Licensor and any individual or Legal Entity\n      on behalf of whom a Contribution has been received by Licensor and\n      subsequently incorporated within the Work.\n\n   2. Grant of Copyright License. Subject to the terms and conditions of\n      this License, each Contributor hereby grants to You a perpetual,\n      worldwide, non-exclusive, no-charge, royalty-free, irrevocable\n      copyright license to reproduce, prepare Derivative Works of,\n      publicly display, publicly perform, sublicense, and distribute the\n      Work and such Derivative Works in Source or Object form.\n\n   3. Grant of Patent License. Subject to the terms and conditions of\n      this License, each Contributor hereby grants to You a perpetual,\n      worldwide, non-exclusive, no-charge, royalty-free, irrevocable\n      (except as stated in this section) patent license to make, have made,\n      use, offer to sell, sell, import, and otherwise transfer the Work,\n      where such license applies only to those patent claims licensable\n      by such Contributor that are necessarily infringed by their\n      Contribution(s) alone or by combination of their Contribution(s)\n      with the Work to which such Contribution(s) was submitted. If You\n      institute patent litigation against any entity (including a\n      cross-claim or counterclaim in a lawsuit) alleging that the Work\n      or a Contribution incorporated within the Work constitutes direct\n      or contributory patent infringement, then any patent licenses\n      granted to You under this License for that Work shall terminate\n      as of the date such litigation is filed.\n\n   4. Redistribution. You may reproduce and distribute copies of the\n      Work or Derivative Works thereof in any medium, with or without\n      modifications, and in Source or Object form, provided that You\n      meet the following conditions:\n\n      (a) You must give any other recipients of the Work or\n          Derivative Works a copy of this License; and\n\n      (b) You must cause any modified files to carry prominent notices\n          stating that You changed the files; and\n\n      (c) You must retain, in the Source form of any Derivative Works\n          that You distribute, all copyright, patent, trademark, and\n          attribution notices from the Source form of the Work,\n          excluding those notices that do not pertain to any part of\n          the Derivative Works; and\n\n      (d) If the Work includes a \"NOTICE\" text file as part of its\n          distribution, then any Derivative Works that You distribute must\n          include a readable copy of the attribution notices contained\n          within such NOTICE file, excluding those notices that do not\n          pertain to any part of the Derivative Works, in at least one\n          of the following places: within a NOTICE text file distributed\n          as part of the Derivative Works; within the Source form or\n          documentation, if provided along with the Derivative Works; or,\n          within a display generated by the Derivative Works, if and\n          wherever such third-party notices normally appear. The contents\n          of the NOTICE file are for informational purposes only and\n          do not modify the License. You may add Your own attribution\n          notices within Derivative Works that You distribute, alongside\n          or as an addendum to the NOTICE text from the Work, provided\n          that such additional attribution notices cannot be construed\n          as modifying the License.\n\n      You may add Your own copyright statement to Your modifications and\n      may provide additional or different license terms and conditions\n      for use, reproduction, or distribution of Your modifications, or\n      for any such Derivative Works as a whole, provided Your use,\n      reproduction, and distribution of the Work otherwise complies with\n      the conditions stated in this License.\n\n   5. Submission of Contributions. Unless You explicitly state otherwise,\n      any Contribution intentionally submitted for inclusion in the Work\n      by You to the Licensor shall be under the terms and conditions of\n      this License, without any additional terms or conditions.\n      Notwithstanding the above, nothing herein shall supersede or modify\n      the terms of any separate license agreement you may have executed\n      with Licensor regarding such Contributions.\n\n   6. Trademarks. This License does not grant permission to use the trade\n      names, trademarks, service marks, or product names of the Licensor,\n      except as required for reasonable and customary use in describing the\n      origin of the Work and reproducing the content of the NOTICE file.\n\n   7. Disclaimer of Warranty. Unless required by applicable law or\n      agreed to in writing, Licensor provides the Work (and each\n      Contributor provides its Contributions) on an \"AS IS\" BASIS,\n      WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or\n      implied, including, without limitation, any warranties or conditions\n      of TITLE, NON-INFRINGEMENT, MERCHANTABILITY, or FITNESS FOR A\n      PARTICULAR PURPOSE. You are solely responsible for determining the\n      appropriateness of using or redistributing the Work and assume any\n      risks associated with Your exercise of permissions under this License.\n\n   8. Limitation of Liability. In no event and under no legal theory,\n      whether in tort (including negligence), contract, or otherwise,\n      unless required by applicable law (such as deliberate and grossly\n      negligent acts) or agreed to in writing, shall any Contributor be\n      liable to You for damages, including any direct, indirect, special,\n      incidental, or consequential damages of any character arising as a\n      result of this License or out of the use or inability to use the\n      Work (including but not limited to damages for loss of goodwill,\n      work stoppage, computer failure or malfunction, or any and all\n      other commercial damages or losses), even if such Contributor\n      has been advised of the possibility of such damages.\n\n   9. Accepting Warranty or Additional Liability. While redistributing\n      the Work or Derivative Works thereof, You may choose to offer,\n      and charge a fee for, acceptance of support, warranty, indemnity,\n      or other liability obligations and/or rights consistent with this\n      License. However, in accepting such obligations, You may act only\n      on Your own behalf and on Your sole responsibility, not on behalf\n      of any other Contributor, and only if You agree to indemnify,\n      defend, and hold each Contributor harmless for any liability\n      incurred by, or claims asserted against, such Contributor by reason\n      of your accepting any such warranty or additional liability.\n\n   END OF TERMS AND CONDITIONS\n\n   APPENDIX: How to apply the Apache License to your work.\n\n      To apply the Apache License to your work, attach the following\n      boilerplate notice, with the fields enclosed by brackets \"[]\"\n      replaced with your own identifying information. (Don't include\n      the brackets!)  The text should be enclosed in the appropriate\n      comment syntax for the file format. We also recommend that a\n      file or class name and description of purpose be included on the\n      same \"printed page\" as the copyright notice for easier\n      identification within third-party archives.\n\n   Copyright [yyyy] [name of copyright owner]\n\n   Licensed under the Apache License, Version 2.0 (the \"License\");\n   you may not use this file except in compliance with the License.\n   You may obtain a copy of the License at\n\n       http://www.apache.org/licenses/LICENSE-2.0\n\n   Unless required by applicable law or agreed to in writing, software\n   distributed under the License is distributed on an \"AS IS\" BASIS,\n   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.\n   See the License for the specific language governing permissions and\n   limitations under the License.\n"
  },
  "metadataSources": {
    "podTemplate": "https://github.com/kubernetes/kubernetes/blob/v1.37.0/pkg/controller/controller_utils.go#L567-L590",
    "cronJobTemplate": "https://github.com/kubernetes/kubernetes/blob/v1.37.0/pkg/controller/cronjob/utils.go#L244-L267",
    "statefulSetClaims": "https://github.com/kubernetes/kubernetes/blob/v1.37.0/pkg/controller/statefulset/stateful_set_utils.go#L400-L417"
  }
}

export const roots: Record<string, string> = {
  "ConfigMap": "io.k8s.api.core.v1.ConfigMap",
  "CronJob": "io.k8s.api.batch.v1.CronJob",
  "DaemonSet": "io.k8s.api.apps.v1.DaemonSet",
  "Deployment": "io.k8s.api.apps.v1.Deployment",
  "Ingress": "io.k8s.api.networking.v1.Ingress",
  "IngressClass": "io.k8s.api.networking.v1.IngressClass",
  "Job": "io.k8s.api.batch.v1.Job",
  "NetworkPolicy": "io.k8s.api.networking.v1.NetworkPolicy",
  "PersistentVolume": "io.k8s.api.core.v1.PersistentVolume",
  "PersistentVolumeClaim": "io.k8s.api.core.v1.PersistentVolumeClaim",
  "Secret": "io.k8s.api.core.v1.Secret",
  "Service": "io.k8s.api.core.v1.Service",
  "StatefulSet": "io.k8s.api.apps.v1.StatefulSet",
  "StorageClass": "io.k8s.api.storage.v1.StorageClass"
}

export const schemas: Record<string, Schema> = {
  "io.k8s.api.apps.v1.DaemonSet": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.apps.v1.DaemonSetSpec",
        "description": "The desired behavior of this daemon set."
      }
    },
    "required": [
      "spec"
    ]
  },
  "io.k8s.api.apps.v1.DaemonSetSpec": {
    "type": "object",
    "properties": {
      "minReadySeconds": {
        "type": "integer",
        "format": "int32",
        "description": "The minimum number of seconds for which a newly created DaemonSet pod should be ready without any of its container crashing, for it to be considered available."
      },
      "revisionHistoryLimit": {
        "type": "integer",
        "format": "int32",
        "description": "The number of old history to retain to allow rollback."
      },
      "selector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "A label query over pods that are managed by the daemon set."
      },
      "template": {
        "ref": "io.k8s.api.core.v1.PodTemplateSpec",
        "description": "An object that describes the pod that will be created."
      },
      "updateStrategy": {
        "ref": "io.k8s.api.apps.v1.DaemonSetUpdateStrategy",
        "description": "An update strategy to replace existing DaemonSet pods with new pods."
      }
    },
    "required": [
      "selector",
      "template"
    ]
  },
  "io.k8s.api.apps.v1.DaemonSetUpdateStrategy": {
    "type": "object",
    "properties": {
      "rollingUpdate": {
        "ref": "io.k8s.api.apps.v1.RollingUpdateDaemonSet",
        "description": "Rolling update config params."
      },
      "type": {
        "type": "string",
        "enum": [
          "OnDelete",
          "RollingUpdate"
        ],
        "description": "Type of daemon set update."
      }
    }
  },
  "io.k8s.api.apps.v1.Deployment": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.apps.v1.DeploymentSpec",
        "description": "Specification of the desired behavior of the Deployment."
      }
    },
    "required": [
      "spec"
    ]
  },
  "io.k8s.api.apps.v1.DeploymentSpec": {
    "type": "object",
    "properties": {
      "minReadySeconds": {
        "type": "integer",
        "format": "int32",
        "description": "Minimum number of seconds for which a newly created pod should be ready without any of its container crashing, for it to be considered available."
      },
      "paused": {
        "type": "boolean",
        "description": "Indicates that the deployment is paused."
      },
      "progressDeadlineSeconds": {
        "type": "integer",
        "format": "int32",
        "description": "The maximum time in seconds for a deployment to make progress before it is considered to be failed."
      },
      "replicas": {
        "type": "integer",
        "format": "int32",
        "description": "Number of desired pods."
      },
      "revisionHistoryLimit": {
        "type": "integer",
        "format": "int32",
        "description": "The number of old ReplicaSets to retain to allow rollback."
      },
      "selector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "Label selector for pods."
      },
      "strategy": {
        "ref": "io.k8s.api.apps.v1.DeploymentStrategy",
        "description": "The deployment strategy to use to replace existing pods with new ones."
      },
      "template": {
        "ref": "io.k8s.api.core.v1.PodTemplateSpec",
        "description": "Template describes the pods that will be created."
      }
    },
    "required": [
      "selector",
      "template"
    ]
  },
  "io.k8s.api.apps.v1.DeploymentStrategy": {
    "type": "object",
    "properties": {
      "rollingUpdate": {
        "ref": "io.k8s.api.apps.v1.RollingUpdateDeployment",
        "description": "Rolling update config params."
      },
      "type": {
        "type": "string",
        "enum": [
          "Recreate",
          "RollingUpdate"
        ],
        "description": "Type of deployment."
      }
    }
  },
  "io.k8s.api.apps.v1.RollingUpdateDaemonSet": {
    "type": "object",
    "properties": {
      "maxSurge": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "The maximum number of nodes with an existing available DaemonSet pod that can have an updated DaemonSet pod during during an update."
      },
      "maxUnavailable": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "The maximum number of DaemonSet pods that can be unavailable during the update."
      }
    }
  },
  "io.k8s.api.apps.v1.RollingUpdateDeployment": {
    "type": "object",
    "properties": {
      "maxSurge": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "The maximum number of pods that can be scheduled above the desired number of pods."
      },
      "maxUnavailable": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "The maximum number of pods that can be unavailable during the update."
      }
    }
  },
  "io.k8s.api.apps.v1.RollingUpdateStatefulSetStrategy": {
    "type": "object",
    "properties": {
      "maxUnavailable": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "The maximum number of pods that can be unavailable during the update."
      },
      "partition": {
        "type": "integer",
        "format": "int32",
        "description": "Partition indicates the ordinal at which the StatefulSet should be partitioned for updates."
      }
    }
  },
  "io.k8s.api.apps.v1.StatefulSet": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.apps.v1.StatefulSetSpec",
        "description": "Spec defines the desired identities of pods in this set."
      }
    },
    "required": [
      "spec"
    ]
  },
  "io.k8s.api.apps.v1.StatefulSetOrdinals": {
    "type": "object",
    "properties": {
      "start": {
        "type": "integer",
        "format": "int32",
        "description": "start is the number representing the first replica's index."
      }
    }
  },
  "io.k8s.api.apps.v1.StatefulSetPersistentVolumeClaimRetentionPolicy": {
    "type": "object",
    "properties": {
      "whenDeleted": {
        "type": "string",
        "description": "WhenDeleted specifies what happens to PVCs created from StatefulSet VolumeClaimTemplates when the StatefulSet is deleted."
      },
      "whenScaled": {
        "type": "string",
        "description": "WhenScaled specifies what happens to PVCs created from StatefulSet VolumeClaimTemplates when the StatefulSet is scaled down."
      }
    }
  },
  "io.k8s.api.apps.v1.StatefulSetSpec": {
    "type": "object",
    "properties": {
      "minReadySeconds": {
        "type": "integer",
        "format": "int32",
        "description": "Minimum number of seconds for which a newly created pod should be ready without any of its container crashing for it to be considered available."
      },
      "ordinals": {
        "ref": "io.k8s.api.apps.v1.StatefulSetOrdinals",
        "description": "ordinals controls the numbering of replica indices in a StatefulSet."
      },
      "persistentVolumeClaimRetentionPolicy": {
        "ref": "io.k8s.api.apps.v1.StatefulSetPersistentVolumeClaimRetentionPolicy",
        "description": "persistentVolumeClaimRetentionPolicy describes the lifecycle of persistent volume claims created from volumeClaimTemplates."
      },
      "podManagementPolicy": {
        "type": "string",
        "enum": [
          "OrderedReady",
          "Parallel"
        ],
        "description": "podManagementPolicy controls how pods are created during initial scale up, when replacing pods on nodes, or when scaling down."
      },
      "replicas": {
        "type": "integer",
        "format": "int32",
        "description": "replicas is the desired number of replicas of the given Template."
      },
      "revisionHistoryLimit": {
        "type": "integer",
        "format": "int32",
        "description": "revisionHistoryLimit is the maximum number of revisions that will be maintained in the StatefulSet's revision history."
      },
      "selector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "selector is a label query over pods that should match the replica count."
      },
      "serviceName": {
        "type": "string",
        "description": "serviceName is the name of the service that governs this StatefulSet."
      },
      "template": {
        "ref": "io.k8s.api.core.v1.PodTemplateSpec",
        "description": "template is the object that describes the pod that will be created if insufficient replicas are detected."
      },
      "updateStrategy": {
        "ref": "io.k8s.api.apps.v1.StatefulSetUpdateStrategy",
        "description": "updateStrategy indicates the StatefulSetUpdateStrategy that will be employed to update Pods in the StatefulSet when a revision is made to Template."
      },
      "volumeClaimTemplates": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.PersistentVolumeClaim",
          "properties": {
            "metadata": {
              "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
              "properties": {
                "annotations": {
                  "type": "object",
                  "additionalProperties": {
                    "type": "string"
                  },
                  "description": "Annotations is an unstructured key value map stored with a resource that may be set by external tools to store and retrieve arbitrary metadata."
                },
                "finalizers": {
                  "type": "array",
                  "items": {
                    "type": "string"
                  },
                  "description": "Must be empty before the object is deleted from the registry."
                },
                "labels": {
                  "type": "object",
                  "additionalProperties": {
                    "type": "string"
                  },
                  "description": "Map of string keys and values that can be used to organize and categorize (scope and select) objects."
                },
                "name": {
                  "type": "string",
                  "description": "Name must be unique within a namespace."
                },
                "ownerReferences": {
                  "type": "array",
                  "items": {
                    "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.OwnerReference"
                  },
                  "description": "List of objects depended by this object."
                }
              },
              "description": "Standard object's metadata."
            },
            "spec": {
              "ref": "io.k8s.api.core.v1.PersistentVolumeClaimSpec",
              "description": "spec defines the desired characteristics of a volume requested by a pod author."
            }
          }
        },
        "description": "volumeClaimTemplates is a list of claims that pods are allowed to reference."
      }
    },
    "required": [
      "selector",
      "template"
    ]
  },
  "io.k8s.api.apps.v1.StatefulSetUpdateStrategy": {
    "type": "object",
    "properties": {
      "rollingUpdate": {
        "ref": "io.k8s.api.apps.v1.RollingUpdateStatefulSetStrategy",
        "description": "RollingUpdate is used to communicate parameters when Type is RollingUpdateStatefulSetStrategyType."
      },
      "type": {
        "type": "string",
        "enum": [
          "OnDelete",
          "Recreate",
          "RollingUpdate"
        ],
        "description": "Type indicates the type of the StatefulSetUpdateStrategy."
      }
    }
  },
  "io.k8s.api.batch.v1.CronJob": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.batch.v1.CronJobSpec",
        "description": "Specification of the desired behavior of a cron job, including the schedule."
      }
    },
    "required": [
      "spec"
    ]
  },
  "io.k8s.api.batch.v1.CronJobSpec": {
    "type": "object",
    "properties": {
      "concurrencyPolicy": {
        "type": "string",
        "enum": [
          "Allow",
          "Forbid",
          "Replace"
        ],
        "description": "Specifies how to treat concurrent executions of a Job."
      },
      "failedJobsHistoryLimit": {
        "type": "integer",
        "format": "int32",
        "description": "The number of failed finished jobs to retain."
      },
      "jobTemplate": {
        "ref": "io.k8s.api.batch.v1.JobTemplateSpec",
        "description": "Specifies the job that will be created when executing a CronJob."
      },
      "schedule": {
        "type": "string",
        "description": "The schedule in Cron format"
      },
      "startingDeadlineSeconds": {
        "type": "integer",
        "format": "int64",
        "description": "Optional deadline in seconds for starting the job if it misses scheduled time for any reason."
      },
      "successfulJobsHistoryLimit": {
        "type": "integer",
        "format": "int32",
        "description": "The number of successful finished jobs to retain."
      },
      "suspend": {
        "type": "boolean",
        "description": "This flag tells the controller to suspend subsequent executions, it does not apply to already started executions."
      },
      "timeZone": {
        "type": "string",
        "description": "The time zone name for the given schedule"
      }
    },
    "required": [
      "schedule",
      "jobTemplate"
    ]
  },
  "io.k8s.api.batch.v1.Job": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.batch.v1.JobSpec",
        "description": "Specification of the desired behavior of a job."
      }
    }
  },
  "io.k8s.api.batch.v1.JobSchedulingConfiguration": {
    "type": "object",
    "properties": {
      "disruptionMode": {
        "ref": "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupDisruptionMode",
        "description": "DisruptionMode defines the mode in which the Job's pods can be disrupted."
      },
      "resourceClaims": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupResourceClaim"
        },
        "description": "ResourceClaims defines which ResourceClaims may be shared among Pods in the Job."
      },
      "schedulingConstraints": {
        "ref": "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupSchedulingConstraints",
        "description": "SchedulingConstraints defines scheduling constraints (e.g. topology) for the Job's pods."
      },
      "schedulingPolicy": {
        "ref": "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupSchedulingPolicy",
        "description": "SchedulingPolicy defines the scheduling policy for this Job."
      }
    }
  },
  "io.k8s.api.batch.v1.JobSpec": {
    "type": "object",
    "properties": {
      "activeDeadlineSeconds": {
        "type": "integer",
        "format": "int64",
        "description": "Specifies the duration in seconds relative to the startTime that the job may be continuously active before the system tries to terminate it; value must be positive integer."
      },
      "backoffLimit": {
        "type": "integer",
        "format": "int32",
        "description": "Specifies the number of retries before marking this job failed."
      },
      "backoffLimitPerIndex": {
        "type": "integer",
        "format": "int32",
        "description": "Specifies the limit for the number of retries within an index before marking this index as failed."
      },
      "completionMode": {
        "type": "string",
        "enum": [
          "Indexed",
          "NonIndexed"
        ],
        "description": "completionMode specifies how Pod completions are tracked."
      },
      "completions": {
        "type": "integer",
        "format": "int32",
        "description": "Specifies the desired number of successfully finished pods the job should be run with."
      },
      "managedBy": {
        "type": "string",
        "description": "ManagedBy field indicates the controller that manages a Job."
      },
      "manualSelector": {
        "type": "boolean",
        "description": "manualSelector controls generation of pod labels and pod selectors."
      },
      "maxFailedIndexes": {
        "type": "integer",
        "format": "int32",
        "description": "Specifies the maximal number of failed indexes before marking the Job as failed, when backoffLimitPerIndex is set."
      },
      "parallelism": {
        "type": "integer",
        "format": "int32",
        "description": "Specifies the maximum desired number of pods the job should run at any given time."
      },
      "podFailurePolicy": {
        "ref": "io.k8s.api.batch.v1.PodFailurePolicy",
        "description": "Specifies the policy of handling failed pods."
      },
      "podReplacementPolicy": {
        "type": "string",
        "enum": [
          "Failed",
          "TerminatingOrFailed"
        ],
        "description": "podReplacementPolicy specifies when to create replacement Pods."
      },
      "scheduling": {
        "ref": "io.k8s.api.batch.v1.JobSchedulingConfiguration",
        "description": "scheduling defines the Workload-aware Scheduling configuration for this Job."
      },
      "selector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "A label query over pods that should match the pod count."
      },
      "successPolicy": {
        "ref": "io.k8s.api.batch.v1.SuccessPolicy",
        "description": "successPolicy specifies the policy when the Job can be declared as succeeded."
      },
      "suspend": {
        "type": "boolean",
        "description": "suspend specifies whether the Job controller should create Pods or not."
      },
      "template": {
        "ref": "io.k8s.api.core.v1.PodTemplateSpec",
        "description": "Describes the pod that will be created when executing a job."
      },
      "ttlSecondsAfterFinished": {
        "type": "integer",
        "format": "int32",
        "description": "ttlSecondsAfterFinished limits the lifetime of a Job that has finished execution (either Complete or Failed)."
      }
    },
    "required": [
      "template"
    ]
  },
  "io.k8s.api.batch.v1.JobTemplateSpec": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "properties": {
          "annotations": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Annotations is an unstructured key value map stored with a resource that may be set by external tools to store and retrieve arbitrary metadata."
          },
          "labels": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Map of string keys and values that can be used to organize and categorize (scope and select) objects."
          }
        },
        "description": "Standard object's metadata of the jobs created from this template."
      },
      "spec": {
        "ref": "io.k8s.api.batch.v1.JobSpec",
        "description": "Specification of the desired behavior of the job."
      }
    }
  },
  "io.k8s.api.batch.v1.PodFailurePolicy": {
    "type": "object",
    "properties": {
      "rules": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.batch.v1.PodFailurePolicyRule"
        },
        "description": "A list of pod failure policy rules."
      }
    },
    "required": [
      "rules"
    ]
  },
  "io.k8s.api.batch.v1.PodFailurePolicyOnExitCodesRequirement": {
    "type": "object",
    "properties": {
      "containerName": {
        "type": "string",
        "description": "Restricts the check for exit codes to the container with the specified name."
      },
      "operator": {
        "type": "string",
        "enum": [
          "In",
          "NotIn"
        ],
        "description": "Represents the relationship between the container exit code(s) and the specified values."
      },
      "values": {
        "type": "array",
        "items": {
          "type": "integer",
          "format": "int32"
        },
        "description": "Specifies the set of values."
      }
    },
    "required": [
      "operator",
      "values"
    ]
  },
  "io.k8s.api.batch.v1.PodFailurePolicyOnPodConditionsPattern": {
    "type": "object",
    "properties": {
      "status": {
        "type": "string",
        "description": "Specifies the required Pod condition status."
      },
      "type": {
        "type": "string",
        "description": "Specifies the required Pod condition type."
      }
    },
    "required": [
      "type"
    ]
  },
  "io.k8s.api.batch.v1.PodFailurePolicyRule": {
    "type": "object",
    "properties": {
      "action": {
        "type": "string",
        "enum": [
          "Count",
          "FailIndex",
          "FailJob",
          "Ignore"
        ],
        "description": "Specifies the action taken on a pod failure when the requirements are satisfied."
      },
      "onExitCodes": {
        "ref": "io.k8s.api.batch.v1.PodFailurePolicyOnExitCodesRequirement",
        "description": "Represents the requirement on the container exit codes."
      },
      "onPodConditions": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.batch.v1.PodFailurePolicyOnPodConditionsPattern"
        },
        "description": "Represents the requirement on the pod conditions."
      }
    },
    "required": [
      "action"
    ]
  },
  "io.k8s.api.batch.v1.SuccessPolicy": {
    "type": "object",
    "properties": {
      "rules": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.batch.v1.SuccessPolicyRule"
        },
        "description": "rules represents the list of alternative rules for the declaring the Jobs as successful before `.status.succeeded >= .spec.completions`."
      }
    },
    "required": [
      "rules"
    ]
  },
  "io.k8s.api.batch.v1.SuccessPolicyRule": {
    "type": "object",
    "properties": {
      "succeededCount": {
        "type": "integer",
        "format": "int32",
        "description": "succeededCount specifies the minimal required size of the actual set of the succeeded indexes for the Job."
      },
      "succeededIndexes": {
        "type": "string",
        "description": "succeededIndexes specifies the set of indexes which need to be contained in the actual set of the succeeded indexes for the Job."
      }
    }
  },
  "io.k8s.api.core.v1.AWSElasticBlockStoreVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type of the volume that you want to mount."
      },
      "partition": {
        "type": "integer",
        "format": "int32",
        "description": "partition is the partition in the volume that you want to mount."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly value true will force the readOnly setting in VolumeMounts."
      },
      "volumeID": {
        "type": "string",
        "description": "volumeID is unique ID of the persistent disk resource in AWS (Amazon EBS volume)."
      }
    },
    "required": [
      "volumeID"
    ]
  },
  "io.k8s.api.core.v1.Affinity": {
    "type": "object",
    "properties": {
      "nodeAffinity": {
        "ref": "io.k8s.api.core.v1.NodeAffinity",
        "description": "Describes node affinity scheduling rules for the pod."
      },
      "podAffinity": {
        "ref": "io.k8s.api.core.v1.PodAffinity",
        "description": "Describes pod affinity scheduling rules (e.g. co-locate this pod in the same node, zone, etc."
      },
      "podAntiAffinity": {
        "ref": "io.k8s.api.core.v1.PodAntiAffinity",
        "description": "Describes pod anti-affinity scheduling rules (e.g. avoid putting this pod in the same node, zone, etc."
      }
    }
  },
  "io.k8s.api.core.v1.AppArmorProfile": {
    "type": "object",
    "properties": {
      "localhostProfile": {
        "type": "string",
        "description": "localhostProfile indicates a profile loaded on the node that should be used."
      },
      "type": {
        "type": "string",
        "enum": [
          "Localhost",
          "RuntimeDefault",
          "Unconfined"
        ],
        "description": "type indicates which kind of AppArmor profile will be applied."
      }
    },
    "required": [
      "type"
    ]
  },
  "io.k8s.api.core.v1.AzureDiskVolumeSource": {
    "type": "object",
    "properties": {
      "cachingMode": {
        "type": "string",
        "enum": [
          "None",
          "ReadOnly",
          "ReadWrite"
        ],
        "description": "cachingMode is the Host Caching mode: None, Read Only, Read Write."
      },
      "diskName": {
        "type": "string",
        "description": "diskName is the Name of the data disk in the blob storage"
      },
      "diskURI": {
        "type": "string",
        "description": "diskURI is the URI of data disk in the blob storage"
      },
      "fsType": {
        "type": "string",
        "description": "fsType is Filesystem type to mount."
      },
      "kind": {
        "type": "string",
        "enum": [
          "Dedicated",
          "Managed",
          "Shared"
        ],
        "description": "kind expected values are Shared: multiple blob disks per storage account Dedicated: single blob disk per storage account Managed: azure managed data disk (only in managed availability set)."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly Defaults to false (read/write)."
      }
    },
    "required": [
      "diskName",
      "diskURI"
    ]
  },
  "io.k8s.api.core.v1.AzureFilePersistentVolumeSource": {
    "type": "object",
    "properties": {
      "readOnly": {
        "type": "boolean",
        "description": "readOnly defaults to false (read/write)."
      },
      "secretName": {
        "type": "string",
        "description": "secretName is the name of secret that contains Azure Storage Account Name and Key"
      },
      "secretNamespace": {
        "type": "string",
        "description": "secretNamespace is the namespace of the secret that contains Azure Storage Account Name and Key default is the same as the Pod"
      },
      "shareName": {
        "type": "string",
        "description": "shareName is the azure Share Name"
      }
    },
    "required": [
      "secretName",
      "shareName"
    ]
  },
  "io.k8s.api.core.v1.AzureFileVolumeSource": {
    "type": "object",
    "properties": {
      "readOnly": {
        "type": "boolean",
        "description": "readOnly defaults to false (read/write)."
      },
      "secretName": {
        "type": "string",
        "description": "secretName is the name of secret that contains Azure Storage Account Name and Key"
      },
      "shareName": {
        "type": "string",
        "description": "shareName is the azure share Name"
      }
    },
    "required": [
      "secretName",
      "shareName"
    ]
  },
  "io.k8s.api.core.v1.CSIPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "controllerExpandSecretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "controllerExpandSecretRef is a reference to the secret object containing sensitive information to pass to the CSI driver to complete the CSI ControllerExpandVolume call."
      },
      "controllerPublishSecretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "controllerPublishSecretRef is a reference to the secret object containing sensitive information to pass to the CSI driver to complete the CSI ControllerPublishVolume and ControllerUnpublishVolume calls."
      },
      "driver": {
        "type": "string",
        "description": "driver is the name of the driver to use for this volume."
      },
      "fsType": {
        "type": "string",
        "description": "fsType to mount."
      },
      "nodeExpandSecretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "nodeExpandSecretRef is a reference to the secret object containing sensitive information to pass to the CSI driver to complete the CSI NodeExpandVolume call."
      },
      "nodePublishSecretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "nodePublishSecretRef is a reference to the secret object containing sensitive information to pass to the CSI driver to complete the CSI NodePublishVolume and NodeUnpublishVolume calls."
      },
      "nodeStageSecretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "nodeStageSecretRef is a reference to the secret object containing sensitive information to pass to the CSI driver to complete the CSI NodeStageVolume and NodeStageVolume and NodeUnstageVolume calls."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly value to pass to ControllerPublishVolumeRequest."
      },
      "volumeAttributes": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "volumeAttributes of the volume to publish."
      },
      "volumeHandle": {
        "type": "string",
        "description": "volumeHandle is the unique volume name returned by the CSI volume plugin’s CreateVolume to refer to the volume on all subsequent calls."
      }
    },
    "required": [
      "driver",
      "volumeHandle"
    ]
  },
  "io.k8s.api.core.v1.CSIVolumeSource": {
    "type": "object",
    "properties": {
      "driver": {
        "type": "string",
        "description": "driver is the name of the CSI driver that handles this volume."
      },
      "fsType": {
        "type": "string",
        "description": "fsType to mount."
      },
      "nodePublishSecretRef": {
        "ref": "io.k8s.api.core.v1.LocalObjectReference",
        "description": "nodePublishSecretRef is a reference to the secret object containing sensitive information to pass to the CSI driver to complete the CSI NodePublishVolume and NodeUnpublishVolume calls."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly specifies a read-only configuration for the volume."
      },
      "volumeAttributes": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "volumeAttributes stores driver-specific properties that are passed to the CSI driver."
      }
    },
    "required": [
      "driver"
    ]
  },
  "io.k8s.api.core.v1.Capabilities": {
    "type": "object",
    "properties": {
      "add": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "Added capabilities"
      },
      "drop": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "Removed capabilities"
      }
    }
  },
  "io.k8s.api.core.v1.CephFSPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "monitors": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "monitors is Required: Monitors is a collection of Ceph monitors"
      },
      "path": {
        "type": "string",
        "description": "path is Optional: Used as the mounted root, rather than the full Ceph tree, default is /"
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly is Optional: Defaults to false (read/write)."
      },
      "secretFile": {
        "type": "string",
        "description": "secretFile is Optional: SecretFile is the path to key ring for User, default is /etc/ceph/user.secret"
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "secretRef is Optional: SecretRef is reference to the authentication secret for User, default is empty."
      },
      "user": {
        "type": "string",
        "description": "user is Optional: User is the rados user name, default is admin"
      }
    },
    "required": [
      "monitors"
    ]
  },
  "io.k8s.api.core.v1.CephFSVolumeSource": {
    "type": "object",
    "properties": {
      "monitors": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "monitors is Required: Monitors is a collection of Ceph monitors"
      },
      "path": {
        "type": "string",
        "description": "path is Optional: Used as the mounted root, rather than the full Ceph tree, default is /"
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly is Optional: Defaults to false (read/write)."
      },
      "secretFile": {
        "type": "string",
        "description": "secretFile is Optional: SecretFile is the path to key ring for User, default is /etc/ceph/user.secret"
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.LocalObjectReference",
        "description": "secretRef is Optional: SecretRef is reference to the authentication secret for User, default is empty."
      },
      "user": {
        "type": "string",
        "description": "user is optional: User is the rados user name, default is admin"
      }
    },
    "required": [
      "monitors"
    ]
  },
  "io.k8s.api.core.v1.CinderPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType Filesystem type to mount."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly is Optional: Defaults to false (read/write)."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "secretRef is Optional: points to a secret object containing parameters used to connect to OpenStack."
      },
      "volumeID": {
        "type": "string",
        "description": "volumeID used to identify the volume in cinder."
      }
    },
    "required": [
      "volumeID"
    ]
  },
  "io.k8s.api.core.v1.CinderVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly defaults to false (read/write)."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.LocalObjectReference",
        "description": "secretRef is optional: points to a secret object containing parameters used to connect to OpenStack."
      },
      "volumeID": {
        "type": "string",
        "description": "volumeID used to identify the volume in cinder."
      }
    },
    "required": [
      "volumeID"
    ]
  },
  "io.k8s.api.core.v1.ClientIPConfig": {
    "type": "object",
    "properties": {
      "timeoutSeconds": {
        "type": "integer",
        "format": "int32",
        "description": "timeoutSeconds specifies the seconds of ClientIP type session sticky time."
      }
    }
  },
  "io.k8s.api.core.v1.ClusterTrustBundleProjection": {
    "type": "object",
    "properties": {
      "labelSelector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "Select all ClusterTrustBundles that match this label selector."
      },
      "name": {
        "type": "string",
        "description": "Select a single ClusterTrustBundle by object name."
      },
      "optional": {
        "type": "boolean",
        "description": "If true, don't block pod startup if the referenced ClusterTrustBundle(s) aren't available."
      },
      "path": {
        "type": "string",
        "description": "Relative path from the volume root to write the bundle."
      },
      "signerName": {
        "type": "string",
        "description": "Select all ClusterTrustBundles that match this signer name."
      },
      "user": {
        "type": "integer",
        "format": "int64",
        "description": "user is Optional: The owner UID of the created file."
      }
    },
    "required": [
      "path"
    ]
  },
  "io.k8s.api.core.v1.ConfigMap": {
    "type": "object",
    "properties": {
      "binaryData": {
        "type": "object",
        "additionalProperties": {
          "type": "string",
          "format": "byte"
        },
        "description": "BinaryData contains the binary data."
      },
      "data": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "Data contains the configuration data."
      },
      "immutable": {
        "type": "boolean",
        "description": "Immutable, if set to true, ensures that data stored in the ConfigMap cannot be updated (only object metadata can be modified)."
      },
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      }
    }
  },
  "io.k8s.api.core.v1.ConfigMapEnvSource": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "optional": {
        "type": "boolean",
        "description": "Specify whether the ConfigMap must be defined"
      }
    }
  },
  "io.k8s.api.core.v1.ConfigMapKeySelector": {
    "type": "object",
    "properties": {
      "key": {
        "type": "string",
        "description": "The key to select from the ConfigMap's Data field."
      },
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "optional": {
        "type": "boolean",
        "description": "Specify whether the ConfigMap or its key must be defined"
      }
    },
    "required": [
      "key"
    ]
  },
  "io.k8s.api.core.v1.ConfigMapProjection": {
    "type": "object",
    "properties": {
      "items": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.KeyToPath"
        },
        "description": "items if unspecified, each key-value pair in the Data field of the referenced ConfigMap will be projected into the volume as a file whose name is the key and content is the value."
      },
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "optional": {
        "type": "boolean",
        "description": "optional specify whether the ConfigMap or its keys must be defined"
      }
    }
  },
  "io.k8s.api.core.v1.ConfigMapVolumeSource": {
    "type": "object",
    "properties": {
      "defaultMode": {
        "type": "integer",
        "format": "int32",
        "description": "defaultMode is optional: mode bits used to set permissions on created files by default."
      },
      "defaultUser": {
        "type": "integer",
        "format": "int64",
        "description": "defaultUser is Optional: The owner UID of the created files by default."
      },
      "items": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.KeyToPath"
        },
        "description": "items if unspecified, each key-value pair in the Data field of the referenced ConfigMap will be projected into the volume as a file whose name is the key and content is the value."
      },
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "optional": {
        "type": "boolean",
        "description": "optional specify whether the ConfigMap or its keys must be defined"
      }
    }
  },
  "io.k8s.api.core.v1.Container": {
    "type": "object",
    "properties": {
      "args": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "Arguments to the entrypoint."
      },
      "command": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "Entrypoint array."
      },
      "env": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.EnvVar"
        },
        "description": "List of environment variables to set in the container."
      },
      "envFrom": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.EnvFromSource"
        },
        "description": "List of sources to populate environment variables in the container."
      },
      "image": {
        "type": "string",
        "description": "Container image name."
      },
      "imagePullPolicy": {
        "type": "string",
        "enum": [
          "Always",
          "IfNotPresent",
          "Never"
        ],
        "description": "Image pull policy."
      },
      "lifecycle": {
        "ref": "io.k8s.api.core.v1.Lifecycle",
        "description": "Actions that the management system should take in response to container lifecycle events."
      },
      "livenessProbe": {
        "ref": "io.k8s.api.core.v1.Probe",
        "description": "Periodic probe of container liveness."
      },
      "name": {
        "type": "string",
        "description": "Name of the container specified as a DNS_LABEL."
      },
      "ports": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.ContainerPort"
        },
        "description": "List of ports to expose from the container."
      },
      "readinessProbe": {
        "ref": "io.k8s.api.core.v1.Probe",
        "description": "Periodic probe of container service readiness."
      },
      "resizePolicy": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.ContainerResizePolicy"
        },
        "description": "Resources resize policy for the container."
      },
      "resources": {
        "ref": "io.k8s.api.core.v1.ResourceRequirements",
        "description": "Compute Resources required by this container."
      },
      "restartPolicy": {
        "type": "string",
        "description": "RestartPolicy defines the restart behavior of individual containers in a pod."
      },
      "restartPolicyRules": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.ContainerRestartRule"
        },
        "description": "Represents a list of rules to be checked to determine if the container should be restarted on exit."
      },
      "securityContext": {
        "ref": "io.k8s.api.core.v1.SecurityContext",
        "description": "SecurityContext defines the security options the container should be run with."
      },
      "startupProbe": {
        "ref": "io.k8s.api.core.v1.Probe",
        "description": "StartupProbe indicates that the Pod has successfully initialized."
      },
      "stdin": {
        "type": "boolean",
        "description": "Whether this container should allocate a buffer for stdin in the container runtime."
      },
      "stdinOnce": {
        "type": "boolean",
        "description": "Whether the container runtime should close the stdin channel after it has been opened by a single attach."
      },
      "terminationMessagePath": {
        "type": "string",
        "description": "Optional: Path at which the file to which the container's termination message will be written is mounted into the container's filesystem."
      },
      "terminationMessagePolicy": {
        "type": "string",
        "enum": [
          "FallbackToLogsOnError",
          "File"
        ],
        "description": "Indicate how the termination message should be populated."
      },
      "tty": {
        "type": "boolean",
        "description": "Whether this container should allocate a TTY for itself, also requires 'stdin' to be true."
      },
      "volumeDevices": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.VolumeDevice"
        },
        "description": "volumeDevices is the list of block devices to be used by the container."
      },
      "volumeMounts": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.VolumeMount"
        },
        "description": "Pod volumes to mount into the container's filesystem."
      },
      "workingDir": {
        "type": "string",
        "description": "Container's working directory."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.core.v1.ContainerPort": {
    "type": "object",
    "properties": {
      "containerPort": {
        "type": "integer",
        "format": "int32",
        "description": "Number of port to expose on the pod's IP address."
      },
      "hostIP": {
        "type": "string",
        "description": "What host IP to bind the external port to."
      },
      "hostPort": {
        "type": "integer",
        "format": "int32",
        "description": "Number of port to expose on the host."
      },
      "name": {
        "type": "string",
        "description": "If specified, this must be an IANA_SVC_NAME and unique within the pod."
      },
      "protocol": {
        "type": "string",
        "enum": [
          "SCTP",
          "TCP",
          "UDP"
        ],
        "description": "Protocol for port."
      }
    },
    "required": [
      "containerPort"
    ]
  },
  "io.k8s.api.core.v1.ContainerResizePolicy": {
    "type": "object",
    "properties": {
      "resourceName": {
        "type": "string",
        "description": "Name of the resource to which this resource resize policy applies."
      },
      "restartPolicy": {
        "type": "string",
        "description": "Restart policy to apply when specified resource is resized."
      }
    },
    "required": [
      "resourceName",
      "restartPolicy"
    ]
  },
  "io.k8s.api.core.v1.ContainerRestartRule": {
    "type": "object",
    "properties": {
      "action": {
        "type": "string",
        "description": "Specifies the action taken on a container exit if the requirements are satisfied."
      },
      "exitCodes": {
        "ref": "io.k8s.api.core.v1.ContainerRestartRuleOnExitCodes",
        "description": "Represents the exit codes to check on container exits."
      }
    },
    "required": [
      "action"
    ]
  },
  "io.k8s.api.core.v1.ContainerRestartRuleOnExitCodes": {
    "type": "object",
    "properties": {
      "operator": {
        "type": "string",
        "description": "Represents the relationship between the container exit code(s) and the specified values."
      },
      "values": {
        "type": "array",
        "items": {
          "type": "integer",
          "format": "int32"
        },
        "description": "Specifies the set of values to check for container exit codes."
      }
    },
    "required": [
      "operator"
    ]
  },
  "io.k8s.api.core.v1.DownwardAPIProjection": {
    "type": "object",
    "properties": {
      "items": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.DownwardAPIVolumeFile"
        },
        "description": "Items is a list of DownwardAPIVolume file"
      }
    }
  },
  "io.k8s.api.core.v1.DownwardAPIVolumeFile": {
    "type": "object",
    "properties": {
      "fieldRef": {
        "ref": "io.k8s.api.core.v1.ObjectFieldSelector",
        "description": "Required: Selects a field of the pod: only annotations, labels, name, namespace and uid are supported."
      },
      "mode": {
        "type": "integer",
        "format": "int32",
        "description": "Optional: mode bits used to set permissions on this file, must be an octal value between 0000 and 0777 or a decimal value between 0 and 511."
      },
      "path": {
        "type": "string",
        "description": "Required: Path is the relative path name of the file to be created."
      },
      "resourceFieldRef": {
        "ref": "io.k8s.api.core.v1.ResourceFieldSelector",
        "description": "Selects a resource of the container: only resources limits and requests (limits.cpu, limits.memory, requests.cpu and requests.memory) are currently supported."
      },
      "user": {
        "type": "integer",
        "format": "int64",
        "description": "user is Optional: The owner UID of the created file."
      }
    },
    "required": [
      "path"
    ]
  },
  "io.k8s.api.core.v1.DownwardAPIVolumeSource": {
    "type": "object",
    "properties": {
      "defaultMode": {
        "type": "integer",
        "format": "int32",
        "description": "Optional: mode bits to use on created files by default."
      },
      "defaultUser": {
        "type": "integer",
        "format": "int64",
        "description": "defaultUser is Optional: The owner UID of the created files by default."
      },
      "items": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.DownwardAPIVolumeFile"
        },
        "description": "Items is a list of downward API volume file"
      }
    }
  },
  "io.k8s.api.core.v1.EmptyDirVolumeSource": {
    "type": "object",
    "properties": {
      "medium": {
        "type": "string",
        "description": "medium represents what type of storage medium should back this directory."
      },
      "mode": {
        "type": "integer",
        "format": "int32",
        "description": "mode specifies the permission bits for the emptyDir directory, in numeric notation (e.g., 0755, 01777)."
      },
      "sizeLimit": {
        "ref": "io.k8s.apimachinery.pkg.api.resource.Quantity",
        "description": "sizeLimit is the total amount of local storage required for this EmptyDir volume."
      }
    }
  },
  "io.k8s.api.core.v1.EnvFromSource": {
    "type": "object",
    "properties": {
      "configMapRef": {
        "ref": "io.k8s.api.core.v1.ConfigMapEnvSource",
        "description": "The ConfigMap to select from"
      },
      "prefix": {
        "type": "string",
        "description": "Optional text to prepend to the name of each environment variable."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.SecretEnvSource",
        "description": "The Secret to select from"
      }
    }
  },
  "io.k8s.api.core.v1.EnvVar": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name of the environment variable."
      },
      "value": {
        "type": "string",
        "description": "Variable references $(VAR_NAME) are expanded using the previously defined environment variables in the container and any service environment variables."
      },
      "valueFrom": {
        "ref": "io.k8s.api.core.v1.EnvVarSource",
        "description": "Source for the environment variable's value."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.core.v1.EnvVarSource": {
    "type": "object",
    "properties": {
      "configMapKeyRef": {
        "ref": "io.k8s.api.core.v1.ConfigMapKeySelector",
        "description": "Selects a key of a ConfigMap."
      },
      "fieldRef": {
        "ref": "io.k8s.api.core.v1.ObjectFieldSelector",
        "description": "Selects a field of the pod: supports metadata.name, metadata.namespace, `metadata.labels['<KEY>']`, `metadata.annotations['<KEY>']`, spec.nodeName, spec.serviceAccountName, status.hostIP, status.podIP, status.podIPs."
      },
      "fileKeyRef": {
        "ref": "io.k8s.api.core.v1.FileKeySelector",
        "description": "FileKeyRef selects a key of the env file."
      },
      "resourceFieldRef": {
        "ref": "io.k8s.api.core.v1.ResourceFieldSelector",
        "description": "Selects a resource of the container: only resources limits and requests (limits.cpu, limits.memory, limits.ephemeral-storage, requests.cpu, requests.memory and requests.ephemeral-storage) are currently supported."
      },
      "secretKeyRef": {
        "ref": "io.k8s.api.core.v1.SecretKeySelector",
        "description": "Selects a key of a secret in the pod's namespace"
      }
    }
  },
  "io.k8s.api.core.v1.EphemeralVolumeSource": {
    "type": "object",
    "properties": {
      "volumeClaimTemplate": {
        "ref": "io.k8s.api.core.v1.PersistentVolumeClaimTemplate",
        "description": "Will be used to create a stand-alone PVC to provision the volume."
      }
    }
  },
  "io.k8s.api.core.v1.EvictionResponder": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "name allows you to identify the responder responding to the Eviction."
      },
      "priority": {
        "type": "integer",
        "format": "int32",
        "description": "priority for this responder."
      }
    },
    "required": [
      "name",
      "priority"
    ]
  },
  "io.k8s.api.core.v1.ExecAction": {
    "type": "object",
    "properties": {
      "command": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "Command is the command line to execute inside the container, the working directory for the command is root ('/') in the container's filesystem."
      }
    }
  },
  "io.k8s.api.core.v1.FCVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "lun": {
        "type": "integer",
        "format": "int32",
        "description": "lun is Optional: FC target lun number"
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly is Optional: Defaults to false (read/write)."
      },
      "targetWWNs": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "targetWWNs is Optional: FC target worldwide names (WWNs)"
      },
      "wwids": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "wwids Optional: FC volume world wide identifiers (wwids) Either wwids or combination of targetWWNs and lun must be set, but not both simultaneously."
      }
    }
  },
  "io.k8s.api.core.v1.FileKeySelector": {
    "type": "object",
    "properties": {
      "key": {
        "type": "string",
        "description": "The key within the env file."
      },
      "optional": {
        "type": "boolean",
        "description": "Specify whether the file or its key must be defined."
      },
      "path": {
        "type": "string",
        "description": "The path within the volume from which to select the file."
      },
      "volumeName": {
        "type": "string",
        "description": "The name of the volume mount containing the env file."
      }
    },
    "required": [
      "volumeName",
      "path",
      "key"
    ]
  },
  "io.k8s.api.core.v1.FlexPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "driver": {
        "type": "string",
        "description": "driver is the name of the driver to use for this volume."
      },
      "fsType": {
        "type": "string",
        "description": "fsType is the Filesystem type to mount."
      },
      "options": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "options is Optional: this field holds extra command options if any."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly is Optional: defaults to false (read/write)."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "secretRef is Optional: SecretRef is reference to the secret object containing sensitive information to pass to the plugin scripts."
      }
    },
    "required": [
      "driver"
    ]
  },
  "io.k8s.api.core.v1.FlexVolumeSource": {
    "type": "object",
    "properties": {
      "driver": {
        "type": "string",
        "description": "driver is the name of the driver to use for this volume."
      },
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "options": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "options is Optional: this field holds extra command options if any."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly is Optional: defaults to false (read/write)."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.LocalObjectReference",
        "description": "secretRef is Optional: secretRef is reference to the secret object containing sensitive information to pass to the plugin scripts."
      }
    },
    "required": [
      "driver"
    ]
  },
  "io.k8s.api.core.v1.FlockerVolumeSource": {
    "type": "object",
    "properties": {
      "datasetName": {
        "type": "string",
        "description": "datasetName is Name of the dataset stored as metadata -> name on the dataset for Flocker should be considered as deprecated"
      },
      "datasetUUID": {
        "type": "string",
        "description": "datasetUUID is the UUID of the dataset."
      }
    }
  },
  "io.k8s.api.core.v1.GCEPersistentDiskVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is filesystem type of the volume that you want to mount."
      },
      "partition": {
        "type": "integer",
        "format": "int32",
        "description": "partition is the partition in the volume that you want to mount."
      },
      "pdName": {
        "type": "string",
        "description": "pdName is unique name of the PD resource in GCE."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the ReadOnly setting in VolumeMounts."
      }
    },
    "required": [
      "pdName"
    ]
  },
  "io.k8s.api.core.v1.GRPCAction": {
    "type": "object",
    "properties": {
      "mode": {
        "type": "string",
        "enum": [
          "Plaintext",
          "TLS"
        ],
        "description": "mode specifies the connection mode for the gRPC health probe."
      },
      "port": {
        "type": "integer",
        "format": "int32",
        "description": "Port number of the gRPC service."
      },
      "service": {
        "type": "string",
        "description": "Service is the name of the service to place in the gRPC HealthCheckRequest"
      }
    },
    "required": [
      "port"
    ]
  },
  "io.k8s.api.core.v1.GitRepoVolumeSource": {
    "type": "object",
    "properties": {
      "directory": {
        "type": "string",
        "description": "directory is the target directory name."
      },
      "repository": {
        "type": "string",
        "description": "repository is the URL"
      },
      "revision": {
        "type": "string",
        "description": "revision is the commit hash for the specified revision."
      }
    },
    "required": [
      "repository"
    ]
  },
  "io.k8s.api.core.v1.GlusterfsPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "endpoints": {
        "type": "string",
        "description": "endpoints is the endpoint name that details Glusterfs topology."
      },
      "endpointsNamespace": {
        "type": "string",
        "description": "endpointsNamespace is the namespace that contains Glusterfs endpoint."
      },
      "path": {
        "type": "string",
        "description": "path is the Glusterfs volume path."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the Glusterfs volume to be mounted with read-only permissions."
      }
    },
    "required": [
      "endpoints",
      "path"
    ]
  },
  "io.k8s.api.core.v1.GlusterfsVolumeSource": {
    "type": "object",
    "properties": {
      "endpoints": {
        "type": "string",
        "description": "endpoints is the endpoint name that details Glusterfs topology."
      },
      "path": {
        "type": "string",
        "description": "path is the Glusterfs volume path."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the Glusterfs volume to be mounted with read-only permissions."
      }
    },
    "required": [
      "endpoints",
      "path"
    ]
  },
  "io.k8s.api.core.v1.HTTPGetAction": {
    "type": "object",
    "properties": {
      "host": {
        "type": "string",
        "description": "Host name to connect to, defaults to the pod IP."
      },
      "httpHeaders": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.HTTPHeader"
        },
        "description": "Custom headers to set in the request."
      },
      "path": {
        "type": "string",
        "description": "Path to access on the HTTP server."
      },
      "port": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "Name or number of the port to access on the container."
      },
      "protocol": {
        "type": "string",
        "enum": [
          "HTTP1",
          "HTTP2"
        ],
        "description": "Protocol selects the wire protocol for the probe connection."
      },
      "scheme": {
        "type": "string",
        "enum": [
          "HTTP",
          "HTTPS"
        ],
        "description": "Scheme to use for connecting to the host."
      }
    },
    "required": [
      "port"
    ]
  },
  "io.k8s.api.core.v1.HTTPHeader": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "The header field name."
      },
      "value": {
        "type": "string",
        "description": "The header field value"
      }
    },
    "required": [
      "name",
      "value"
    ]
  },
  "io.k8s.api.core.v1.HostAlias": {
    "type": "object",
    "properties": {
      "hostnames": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "Hostnames for the above IP address."
      },
      "ip": {
        "type": "string",
        "description": "IP address of the host file entry."
      }
    },
    "required": [
      "ip"
    ]
  },
  "io.k8s.api.core.v1.HostPathVolumeSource": {
    "type": "object",
    "properties": {
      "path": {
        "type": "string",
        "description": "path of the directory on the host."
      },
      "type": {
        "type": "string",
        "enum": [
          "",
          "BlockDevice",
          "CharDevice",
          "Directory",
          "DirectoryOrCreate",
          "File",
          "FileOrCreate",
          "Socket"
        ],
        "description": "type for HostPath Volume Defaults to \"\""
      }
    },
    "required": [
      "path"
    ]
  },
  "io.k8s.api.core.v1.ISCSIPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "chapAuthDiscovery": {
        "type": "boolean",
        "description": "chapAuthDiscovery defines whether support iSCSI Discovery CHAP authentication"
      },
      "chapAuthSession": {
        "type": "boolean",
        "description": "chapAuthSession defines whether support iSCSI Session CHAP authentication"
      },
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type of the volume that you want to mount."
      },
      "initiatorName": {
        "type": "string",
        "description": "initiatorName is the custom iSCSI Initiator Name."
      },
      "iqn": {
        "type": "string",
        "description": "iqn is Target iSCSI Qualified Name."
      },
      "iscsiInterface": {
        "type": "string",
        "description": "iscsiInterface is the interface Name that uses an iSCSI transport."
      },
      "lun": {
        "type": "integer",
        "format": "int32",
        "description": "lun is iSCSI Target Lun number."
      },
      "portals": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "portals is the iSCSI Target Portal List."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the ReadOnly setting in VolumeMounts."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "secretRef is the CHAP Secret for iSCSI target and initiator authentication"
      },
      "targetPortal": {
        "type": "string",
        "description": "targetPortal is iSCSI Target Portal."
      }
    },
    "required": [
      "targetPortal",
      "iqn",
      "lun"
    ]
  },
  "io.k8s.api.core.v1.ISCSIVolumeSource": {
    "type": "object",
    "properties": {
      "chapAuthDiscovery": {
        "type": "boolean",
        "description": "chapAuthDiscovery defines whether support iSCSI Discovery CHAP authentication"
      },
      "chapAuthSession": {
        "type": "boolean",
        "description": "chapAuthSession defines whether support iSCSI Session CHAP authentication"
      },
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type of the volume that you want to mount."
      },
      "initiatorName": {
        "type": "string",
        "description": "initiatorName is the custom iSCSI Initiator Name."
      },
      "iqn": {
        "type": "string",
        "description": "iqn is the target iSCSI Qualified Name."
      },
      "iscsiInterface": {
        "type": "string",
        "description": "iscsiInterface is the interface Name that uses an iSCSI transport."
      },
      "lun": {
        "type": "integer",
        "format": "int32",
        "description": "lun represents iSCSI Target Lun number."
      },
      "portals": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "portals is the iSCSI Target Portal List."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the ReadOnly setting in VolumeMounts."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.LocalObjectReference",
        "description": "secretRef is the CHAP Secret for iSCSI target and initiator authentication"
      },
      "targetPortal": {
        "type": "string",
        "description": "targetPortal is iSCSI Target Portal."
      }
    },
    "required": [
      "targetPortal",
      "iqn",
      "lun"
    ]
  },
  "io.k8s.api.core.v1.ImageVolumeSource": {
    "type": "object",
    "properties": {
      "pullPolicy": {
        "type": "string",
        "enum": [
          "Always",
          "IfNotPresent",
          "Never"
        ],
        "description": "Policy for pulling OCI objects."
      },
      "reference": {
        "type": "string",
        "description": "Required: Image or artifact reference to be used."
      }
    }
  },
  "io.k8s.api.core.v1.KeyToPath": {
    "type": "object",
    "properties": {
      "key": {
        "type": "string",
        "description": "key is the key to project."
      },
      "mode": {
        "type": "integer",
        "format": "int32",
        "description": "mode is Optional: mode bits used to set permissions on this file."
      },
      "path": {
        "type": "string",
        "description": "path is the relative path of the file to map the key to."
      },
      "user": {
        "type": "integer",
        "format": "int64",
        "description": "user is Optional: The owner UID of the created file."
      }
    },
    "required": [
      "key",
      "path"
    ]
  },
  "io.k8s.api.core.v1.Lifecycle": {
    "type": "object",
    "properties": {
      "postStart": {
        "ref": "io.k8s.api.core.v1.LifecycleHandler",
        "description": "PostStart is called immediately after a container is created."
      },
      "preStop": {
        "ref": "io.k8s.api.core.v1.LifecycleHandler",
        "description": "PreStop is called immediately before a container is terminated due to an API request or management event such as liveness/startup probe failure, preemption, resource contention, etc."
      },
      "stopSignal": {
        "type": "string",
        "enum": [
          "SIGABRT",
          "SIGALRM",
          "SIGBUS",
          "SIGCHLD",
          "SIGCLD",
          "SIGCONT",
          "SIGFPE",
          "SIGHUP",
          "SIGILL",
          "SIGINT",
          "SIGIO",
          "SIGIOT",
          "SIGKILL",
          "SIGPIPE",
          "SIGPOLL",
          "SIGPROF",
          "SIGPWR",
          "SIGQUIT",
          "SIGRTMAX",
          "SIGRTMAX-1",
          "SIGRTMAX-10",
          "SIGRTMAX-11",
          "SIGRTMAX-12",
          "SIGRTMAX-13",
          "SIGRTMAX-14",
          "SIGRTMAX-2",
          "SIGRTMAX-3",
          "SIGRTMAX-4",
          "SIGRTMAX-5",
          "SIGRTMAX-6",
          "SIGRTMAX-7",
          "SIGRTMAX-8",
          "SIGRTMAX-9",
          "SIGRTMIN",
          "SIGRTMIN+1",
          "SIGRTMIN+10",
          "SIGRTMIN+11",
          "SIGRTMIN+12",
          "SIGRTMIN+13",
          "SIGRTMIN+14",
          "SIGRTMIN+15",
          "SIGRTMIN+2",
          "SIGRTMIN+3",
          "SIGRTMIN+4",
          "SIGRTMIN+5",
          "SIGRTMIN+6",
          "SIGRTMIN+7",
          "SIGRTMIN+8",
          "SIGRTMIN+9",
          "SIGSEGV",
          "SIGSTKFLT",
          "SIGSTOP",
          "SIGSYS",
          "SIGTERM",
          "SIGTRAP",
          "SIGTSTP",
          "SIGTTIN",
          "SIGTTOU",
          "SIGURG",
          "SIGUSR1",
          "SIGUSR2",
          "SIGVTALRM",
          "SIGWINCH",
          "SIGXCPU",
          "SIGXFSZ"
        ],
        "description": "StopSignal defines which signal will be sent to a container when it is being stopped."
      }
    }
  },
  "io.k8s.api.core.v1.LifecycleHandler": {
    "type": "object",
    "properties": {
      "exec": {
        "ref": "io.k8s.api.core.v1.ExecAction",
        "description": "Exec specifies a command to execute in the container."
      },
      "httpGet": {
        "ref": "io.k8s.api.core.v1.HTTPGetAction",
        "description": "HTTPGet specifies an HTTP GET request to perform."
      },
      "sleep": {
        "ref": "io.k8s.api.core.v1.SleepAction",
        "description": "Sleep represents a duration that the container should sleep."
      },
      "tcpSocket": {
        "ref": "io.k8s.api.core.v1.TCPSocketAction",
        "description": "Deprecated."
      }
    }
  },
  "io.k8s.api.core.v1.LocalObjectReference": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name of the referent."
      }
    }
  },
  "io.k8s.api.core.v1.LocalVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "path": {
        "type": "string",
        "description": "path of the full path to the volume on the node."
      }
    },
    "required": [
      "path"
    ]
  },
  "io.k8s.api.core.v1.NFSVolumeSource": {
    "type": "object",
    "properties": {
      "path": {
        "type": "string",
        "description": "path that is exported by the NFS server."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the NFS export to be mounted with read-only permissions."
      },
      "server": {
        "type": "string",
        "description": "server is the hostname or IP address of the NFS server."
      }
    },
    "required": [
      "server",
      "path"
    ]
  },
  "io.k8s.api.core.v1.NodeAffinity": {
    "type": "object",
    "properties": {
      "preferredDuringSchedulingIgnoredDuringExecution": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.PreferredSchedulingTerm"
        },
        "description": "The scheduler will prefer to schedule pods to nodes that satisfy the affinity expressions specified by this field, but it may choose a node that violates one or more of the expressions."
      },
      "requiredDuringSchedulingIgnoredDuringExecution": {
        "ref": "io.k8s.api.core.v1.NodeSelector",
        "description": "If the affinity requirements specified by this field are not met at scheduling time, the pod will not be scheduled onto the node."
      }
    }
  },
  "io.k8s.api.core.v1.NodeSelector": {
    "type": "object",
    "properties": {
      "nodeSelectorTerms": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.NodeSelectorTerm"
        },
        "description": "Required."
      }
    },
    "required": [
      "nodeSelectorTerms"
    ]
  },
  "io.k8s.api.core.v1.NodeSelectorRequirement": {
    "type": "object",
    "properties": {
      "key": {
        "type": "string",
        "description": "The label key that the selector applies to."
      },
      "operator": {
        "type": "string",
        "enum": [
          "DoesNotExist",
          "Exists",
          "Gt",
          "In",
          "Lt",
          "NotIn"
        ],
        "description": "Represents a key's relationship to a set of values."
      },
      "values": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "An array of string values."
      }
    },
    "required": [
      "key",
      "operator"
    ]
  },
  "io.k8s.api.core.v1.NodeSelectorTerm": {
    "type": "object",
    "properties": {
      "matchExpressions": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.NodeSelectorRequirement"
        },
        "description": "A list of node selector requirements by node's labels."
      },
      "matchFields": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.NodeSelectorRequirement"
        },
        "description": "A list of node selector requirements by node's fields."
      }
    }
  },
  "io.k8s.api.core.v1.ObjectFieldSelector": {
    "type": "object",
    "properties": {
      "apiVersion": {
        "type": "string",
        "description": "Version of the schema the FieldPath is written in terms of, defaults to \"v1\"."
      },
      "fieldPath": {
        "type": "string",
        "description": "Path of the field to select in the specified API version."
      }
    },
    "required": [
      "fieldPath"
    ]
  },
  "io.k8s.api.core.v1.ObjectReference": {
    "type": "object",
    "properties": {
      "apiVersion": {
        "type": "string",
        "description": "API version of the referent."
      },
      "fieldPath": {
        "type": "string",
        "description": "If referring to a piece of an object instead of an entire object, this string should contain a valid JSON/Go field access statement, such as desiredState.manifest.containers[2]."
      },
      "kind": {
        "type": "string",
        "description": "Kind of the referent."
      },
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "namespace": {
        "type": "string",
        "description": "Namespace of the referent."
      },
      "resourceVersion": {
        "type": "string",
        "description": "Specific resourceVersion to which this reference is made, if any."
      },
      "uid": {
        "type": "string",
        "description": "UID of the referent."
      }
    }
  },
  "io.k8s.api.core.v1.PersistentVolume": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "properties": {
          "annotations": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Annotations is an unstructured key value map stored with a resource that may be set by external tools to store and retrieve arbitrary metadata."
          },
          "finalizers": {
            "type": "array",
            "items": {
              "type": "string"
            },
            "description": "Must be empty before the object is deleted from the registry."
          },
          "generateName": {
            "type": "string",
            "description": "GenerateName is an optional prefix, used by the server, to generate a unique name ONLY IF the Name field has not been provided."
          },
          "labels": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Map of string keys and values that can be used to organize and categorize (scope and select) objects."
          },
          "name": {
            "type": "string",
            "description": "Name must be unique within a namespace."
          },
          "ownerReferences": {
            "type": "array",
            "items": {
              "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.OwnerReference"
            },
            "description": "List of objects depended by this object."
          }
        },
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.core.v1.PersistentVolumeSpec",
        "description": "spec defines a specification of a persistent volume owned by the cluster."
      }
    }
  },
  "io.k8s.api.core.v1.PersistentVolumeClaim": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.core.v1.PersistentVolumeClaimSpec",
        "description": "spec defines the desired characteristics of a volume requested by a pod author."
      }
    }
  },
  "io.k8s.api.core.v1.PersistentVolumeClaimSpec": {
    "type": "object",
    "properties": {
      "accessModes": {
        "type": "array",
        "items": {
          "type": "string",
          "enum": [
            "ReadOnlyMany",
            "ReadWriteMany",
            "ReadWriteOnce",
            "ReadWriteOncePod"
          ]
        },
        "description": "accessModes contains the desired access modes the volume should have."
      },
      "dataSource": {
        "ref": "io.k8s.api.core.v1.TypedLocalObjectReference",
        "description": "If the provisioner or an external controller can support the specified data source, it will create a new volume based on the contents of the specified data source."
      },
      "dataSourceRef": {
        "ref": "io.k8s.api.core.v1.TypedObjectReference",
        "description": "dataSourceRef specifies the object from which to populate the volume with data, if a non-empty volume is desired."
      },
      "resources": {
        "ref": "io.k8s.api.core.v1.VolumeResourceRequirements",
        "description": "resources represents the minimum resources the volume should have."
      },
      "selector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "selector is a label query over volumes to consider for binding."
      },
      "storageClassName": {
        "type": "string",
        "description": "storageClassName is the name of the StorageClass required by the claim."
      },
      "volumeAttributesClassName": {
        "type": "string",
        "description": "volumeAttributesClassName may be used to set the VolumeAttributesClass used by this claim."
      },
      "volumeMode": {
        "type": "string",
        "enum": [
          "Block",
          "Filesystem"
        ],
        "description": "volumeMode defines what type of volume is required by the claim."
      },
      "volumeName": {
        "type": "string",
        "description": "volumeName is the binding reference to the PersistentVolume backing this claim."
      }
    }
  },
  "io.k8s.api.core.v1.PersistentVolumeClaimTemplate": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "properties": {
          "annotations": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Annotations is an unstructured key value map stored with a resource that may be set by external tools to store and retrieve arbitrary metadata."
          },
          "labels": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Map of string keys and values that can be used to organize and categorize (scope and select) objects."
          }
        },
        "description": "May contain labels and annotations that will be copied into the PVC when creating it."
      },
      "spec": {
        "ref": "io.k8s.api.core.v1.PersistentVolumeClaimSpec",
        "description": "The specification for the PersistentVolumeClaim."
      }
    },
    "required": [
      "spec"
    ]
  },
  "io.k8s.api.core.v1.PersistentVolumeClaimVolumeSource": {
    "type": "object",
    "properties": {
      "claimName": {
        "type": "string",
        "description": "claimName is the name of a PersistentVolumeClaim in the same namespace as the pod using this volume."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly Will force the ReadOnly setting in VolumeMounts."
      }
    },
    "required": [
      "claimName"
    ]
  },
  "io.k8s.api.core.v1.PersistentVolumeSpec": {
    "type": "object",
    "properties": {
      "accessModes": {
        "type": "array",
        "items": {
          "type": "string",
          "enum": [
            "ReadOnlyMany",
            "ReadWriteMany",
            "ReadWriteOnce",
            "ReadWriteOncePod"
          ]
        },
        "description": "accessModes contains all ways the volume can be mounted."
      },
      "awsElasticBlockStore": {
        "ref": "io.k8s.api.core.v1.AWSElasticBlockStoreVolumeSource",
        "description": "awsElasticBlockStore represents an AWS Disk resource that is attached to a kubelet's host machine and then exposed to the pod."
      },
      "azureDisk": {
        "ref": "io.k8s.api.core.v1.AzureDiskVolumeSource",
        "description": "azureDisk represents an Azure Data Disk mount on the host and bind mount to the pod."
      },
      "azureFile": {
        "ref": "io.k8s.api.core.v1.AzureFilePersistentVolumeSource",
        "description": "azureFile represents an Azure File Service mount on the host and bind mount to the pod."
      },
      "capacity": {
        "type": "object",
        "additionalProperties": {
          "ref": "io.k8s.apimachinery.pkg.api.resource.Quantity"
        },
        "description": "capacity is the description of the persistent volume's resources and capacity."
      },
      "cephfs": {
        "ref": "io.k8s.api.core.v1.CephFSPersistentVolumeSource",
        "description": "cephFS represents a Ceph FS mount on the host that shares a pod's lifetime."
      },
      "cinder": {
        "ref": "io.k8s.api.core.v1.CinderPersistentVolumeSource",
        "description": "cinder represents a cinder volume attached and mounted on kubelets host machine."
      },
      "claimRef": {
        "ref": "io.k8s.api.core.v1.ObjectReference",
        "description": "claimRef is part of a bi-directional binding between PersistentVolume and PersistentVolumeClaim."
      },
      "csi": {
        "ref": "io.k8s.api.core.v1.CSIPersistentVolumeSource",
        "description": "csi represents storage that is handled by an external CSI driver."
      },
      "fc": {
        "ref": "io.k8s.api.core.v1.FCVolumeSource",
        "description": "fc represents a Fibre Channel resource that is attached to a kubelet's host machine and then exposed to the pod."
      },
      "flexVolume": {
        "ref": "io.k8s.api.core.v1.FlexPersistentVolumeSource",
        "description": "flexVolume represents a generic volume resource that is provisioned/attached using an exec based plugin."
      },
      "flocker": {
        "ref": "io.k8s.api.core.v1.FlockerVolumeSource",
        "description": "flocker represents a Flocker volume attached to a kubelet's host machine and exposed to the pod for its usage."
      },
      "gcePersistentDisk": {
        "ref": "io.k8s.api.core.v1.GCEPersistentDiskVolumeSource",
        "description": "gcePersistentDisk represents a GCE Disk resource that is attached to a kubelet's host machine and then exposed to the pod."
      },
      "glusterfs": {
        "ref": "io.k8s.api.core.v1.GlusterfsPersistentVolumeSource",
        "description": "glusterfs represents a Glusterfs volume that is attached to a host and exposed to the pod."
      },
      "hostPath": {
        "ref": "io.k8s.api.core.v1.HostPathVolumeSource",
        "description": "hostPath represents a directory on the host."
      },
      "iscsi": {
        "ref": "io.k8s.api.core.v1.ISCSIPersistentVolumeSource",
        "description": "iscsi represents an ISCSI Disk resource that is attached to a kubelet's host machine and then exposed to the pod."
      },
      "local": {
        "ref": "io.k8s.api.core.v1.LocalVolumeSource",
        "description": "local represents directly-attached storage with node affinity"
      },
      "mountOptions": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "mountOptions is the list of mount options, e.g. [\"ro\", \"soft\"]."
      },
      "nfs": {
        "ref": "io.k8s.api.core.v1.NFSVolumeSource",
        "description": "nfs represents an NFS mount on the host."
      },
      "nodeAffinity": {
        "ref": "io.k8s.api.core.v1.VolumeNodeAffinity",
        "description": "nodeAffinity defines constraints that limit what nodes this volume can be accessed from."
      },
      "persistentVolumeReclaimPolicy": {
        "type": "string",
        "enum": [
          "Delete",
          "Recycle",
          "Retain"
        ],
        "description": "persistentVolumeReclaimPolicy defines what happens to a persistent volume when released from its claim."
      },
      "photonPersistentDisk": {
        "ref": "io.k8s.api.core.v1.PhotonPersistentDiskVolumeSource",
        "description": "photonPersistentDisk represents a PhotonController persistent disk attached and mounted on kubelets host machine."
      },
      "portworxVolume": {
        "ref": "io.k8s.api.core.v1.PortworxVolumeSource",
        "description": "portworxVolume represents a portworx volume attached and mounted on kubelets host machine."
      },
      "quobyte": {
        "ref": "io.k8s.api.core.v1.QuobyteVolumeSource",
        "description": "quobyte represents a Quobyte mount on the host that shares a pod's lifetime."
      },
      "rbd": {
        "ref": "io.k8s.api.core.v1.RBDPersistentVolumeSource",
        "description": "rbd represents a Rados Block Device mount on the host that shares a pod's lifetime."
      },
      "scaleIO": {
        "ref": "io.k8s.api.core.v1.ScaleIOPersistentVolumeSource",
        "description": "scaleIO represents a ScaleIO persistent volume attached and mounted on Kubernetes nodes."
      },
      "storageClassName": {
        "type": "string",
        "description": "storageClassName is the name of StorageClass to which this persistent volume belongs."
      },
      "storageos": {
        "ref": "io.k8s.api.core.v1.StorageOSPersistentVolumeSource",
        "description": "storageOS represents a StorageOS volume that is attached to the kubelet's host machine and mounted into the pod."
      },
      "volumeAttributesClassName": {
        "type": "string",
        "description": "Name of VolumeAttributesClass to which this persistent volume belongs."
      },
      "volumeMode": {
        "type": "string",
        "enum": [
          "Block",
          "Filesystem"
        ],
        "description": "volumeMode defines if a volume is intended to be used with a formatted filesystem or to remain in raw block state."
      },
      "vsphereVolume": {
        "ref": "io.k8s.api.core.v1.VsphereVirtualDiskVolumeSource",
        "description": "vsphereVolume represents a vSphere volume attached and mounted on kubelets host machine."
      }
    }
  },
  "io.k8s.api.core.v1.PhotonPersistentDiskVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "pdID": {
        "type": "string",
        "description": "pdID is the ID that identifies Photon Controller persistent disk"
      }
    },
    "required": [
      "pdID"
    ]
  },
  "io.k8s.api.core.v1.PodAffinity": {
    "type": "object",
    "properties": {
      "preferredDuringSchedulingIgnoredDuringExecution": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.WeightedPodAffinityTerm"
        },
        "description": "The scheduler will prefer to schedule pods to nodes that satisfy the affinity expressions specified by this field, but it may choose a node that violates one or more of the expressions."
      },
      "requiredDuringSchedulingIgnoredDuringExecution": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.PodAffinityTerm"
        },
        "description": "If the affinity requirements specified by this field are not met at scheduling time, the pod will not be scheduled onto the node."
      }
    }
  },
  "io.k8s.api.core.v1.PodAffinityTerm": {
    "type": "object",
    "properties": {
      "labelSelector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "A label query over a set of resources, in this case pods."
      },
      "matchLabelKeys": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "MatchLabelKeys is a set of pod label keys to select which pods will be taken into consideration."
      },
      "mismatchLabelKeys": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "MismatchLabelKeys is a set of pod label keys to select which pods will be taken into consideration."
      },
      "namespaceSelector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "A label query over the set of namespaces that the term applies to."
      },
      "namespaces": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "namespaces specifies a static list of namespace names that the term applies to."
      },
      "topologyKey": {
        "type": "string",
        "description": "This pod should be co-located (affinity) or not co-located (anti-affinity) with the pods matching the labelSelector in the specified namespaces"
      }
    },
    "required": [
      "topologyKey"
    ]
  },
  "io.k8s.api.core.v1.PodAntiAffinity": {
    "type": "object",
    "properties": {
      "preferredDuringSchedulingIgnoredDuringExecution": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.WeightedPodAffinityTerm"
        },
        "description": "The scheduler will prefer to schedule pods to nodes that satisfy the anti-affinity expressions specified by this field, but it may choose a node that violates one or more of the expressions."
      },
      "requiredDuringSchedulingIgnoredDuringExecution": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.PodAffinityTerm"
        },
        "description": "If the anti-affinity requirements specified by this field are not met at scheduling time, the pod will not be scheduled onto the node."
      }
    }
  },
  "io.k8s.api.core.v1.PodCertificateProjection": {
    "type": "object",
    "properties": {
      "certificateChainPath": {
        "type": "string",
        "description": "Write the certificate chain at this path in the projected volume."
      },
      "credentialBundlePath": {
        "type": "string",
        "description": "Write the credential bundle at this path in the projected volume."
      },
      "keyPath": {
        "type": "string",
        "description": "Write the key at this path in the projected volume."
      },
      "keyType": {
        "type": "string",
        "description": "The type of keypair Kubelet will generate for the pod."
      },
      "maxExpirationSeconds": {
        "type": "integer",
        "format": "int32",
        "description": "maxExpirationSeconds is the maximum lifetime permitted for the certificate."
      },
      "signerName": {
        "type": "string",
        "description": "Kubelet's generated CSRs will be addressed to this signer."
      },
      "user": {
        "type": "integer",
        "format": "int64",
        "description": "user is Optional: The owner UID of the created file."
      },
      "userAnnotations": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "userAnnotations allow pod authors to pass additional information to the signer implementation."
      }
    },
    "required": [
      "signerName",
      "keyType"
    ]
  },
  "io.k8s.api.core.v1.PodDNSConfig": {
    "type": "object",
    "properties": {
      "nameservers": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "A list of DNS name server IP addresses."
      },
      "options": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.PodDNSConfigOption"
        },
        "description": "A list of DNS resolver options."
      },
      "searches": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "A list of DNS search domains for host-name lookup."
      }
    }
  },
  "io.k8s.api.core.v1.PodDNSConfigOption": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name is this DNS resolver option's name."
      },
      "value": {
        "type": "string",
        "description": "Value is this DNS resolver option's value."
      }
    }
  },
  "io.k8s.api.core.v1.PodOS": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name is the name of the operating system."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.core.v1.PodReadinessGate": {
    "type": "object",
    "properties": {
      "conditionType": {
        "type": "string",
        "description": "ConditionType refers to a condition in the pod's condition list with matching type."
      }
    },
    "required": [
      "conditionType"
    ]
  },
  "io.k8s.api.core.v1.PodResourceClaim": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name uniquely identifies this resource claim inside the pod."
      },
      "resourceClaimName": {
        "type": "string",
        "description": "ResourceClaimName is the name of a ResourceClaim object in the same namespace as this pod."
      },
      "resourceClaimTemplateName": {
        "type": "string",
        "description": "ResourceClaimTemplateName is the name of a ResourceClaimTemplate object in the same namespace as this pod."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.core.v1.PodSchedulingGate": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name of the scheduling gate."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.core.v1.PodSchedulingGroup": {
    "type": "object",
    "properties": {
      "podGroupName": {
        "type": "string",
        "description": "PodGroupName specifies the name of the standalone PodGroup object that represents the runtime instance of this group."
      }
    }
  },
  "io.k8s.api.core.v1.PodSecurityContext": {
    "type": "object",
    "properties": {
      "appArmorProfile": {
        "ref": "io.k8s.api.core.v1.AppArmorProfile",
        "description": "appArmorProfile is the AppArmor options to use by the containers in this pod."
      },
      "fsGroup": {
        "type": "integer",
        "format": "int64",
        "description": "A special supplemental group that applies to all containers in a pod."
      },
      "fsGroupChangePolicy": {
        "type": "string",
        "enum": [
          "Always",
          "OnRootMismatch"
        ],
        "description": "fsGroupChangePolicy defines behavior of changing ownership and permission of the volume before being exposed inside Pod."
      },
      "runAsGroup": {
        "type": "integer",
        "format": "int64",
        "description": "The GID to run the entrypoint of the container process."
      },
      "runAsNonRoot": {
        "type": "boolean",
        "description": "Indicates that the container must run as a non-root user."
      },
      "runAsUser": {
        "type": "integer",
        "format": "int64",
        "description": "The UID to run the entrypoint of the container process."
      },
      "seLinuxChangePolicy": {
        "type": "string",
        "description": "seLinuxChangePolicy defines how the container's SELinux label is applied to all volumes used by the Pod."
      },
      "seLinuxOptions": {
        "ref": "io.k8s.api.core.v1.SELinuxOptions",
        "description": "The SELinux context to be applied to all containers."
      },
      "seccompProfile": {
        "ref": "io.k8s.api.core.v1.SeccompProfile",
        "description": "The seccomp options to use by the containers in this pod."
      },
      "supplementalGroups": {
        "type": "array",
        "items": {
          "type": "integer",
          "format": "int64"
        },
        "description": "A list of groups applied to the first process run in each container, in addition to the container's primary GID and fsGroup (if specified)."
      },
      "supplementalGroupsPolicy": {
        "type": "string",
        "enum": [
          "Merge",
          "Strict"
        ],
        "description": "Defines how supplemental groups of the first container processes are calculated."
      },
      "sysctls": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.Sysctl"
        },
        "description": "Sysctls hold a list of namespaced sysctls used for the pod."
      },
      "windowsOptions": {
        "ref": "io.k8s.api.core.v1.WindowsSecurityContextOptions",
        "description": "The Windows specific settings applied to all containers."
      }
    }
  },
  "io.k8s.api.core.v1.PodSpec": {
    "type": "object",
    "properties": {
      "activeDeadlineSeconds": {
        "type": "integer",
        "format": "int64",
        "description": "Optional duration in seconds the pod may be active on the node relative to StartTime before the system will actively try to mark it failed and kill associated containers."
      },
      "affinity": {
        "ref": "io.k8s.api.core.v1.Affinity",
        "description": "If specified, the pod's scheduling constraints"
      },
      "automountServiceAccountToken": {
        "type": "boolean",
        "description": "AutomountServiceAccountToken indicates whether a service account token should be automatically mounted."
      },
      "containers": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.Container"
        },
        "description": "List of containers belonging to the pod."
      },
      "dnsConfig": {
        "ref": "io.k8s.api.core.v1.PodDNSConfig",
        "description": "Specifies the DNS parameters of a pod."
      },
      "dnsPolicy": {
        "type": "string",
        "enum": [
          "ClusterFirst",
          "ClusterFirstWithHostNet",
          "Default",
          "None"
        ],
        "description": "Set DNS policy for the pod."
      },
      "enableServiceLinks": {
        "type": "boolean",
        "description": "EnableServiceLinks indicates whether information about services should be injected into pod's environment variables, matching the syntax of Docker links."
      },
      "evictionResponders": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.EvictionResponder"
        },
        "description": "evictionResponders reference responders that react to Evictions based on EvictionRequests."
      },
      "hostAliases": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.HostAlias"
        },
        "description": "HostAliases is an optional list of hosts and IPs that will be injected into the pod's hosts file if specified."
      },
      "hostIPC": {
        "type": "boolean",
        "description": "Use the host's ipc namespace."
      },
      "hostNetwork": {
        "type": "boolean",
        "description": "Host networking requested for this pod."
      },
      "hostPID": {
        "type": "boolean",
        "description": "Use the host's pid namespace."
      },
      "hostUsers": {
        "type": "boolean",
        "description": "Use the host's user namespace."
      },
      "hostname": {
        "type": "string",
        "description": "Specifies the hostname of the Pod If not specified, the pod's hostname will be set to a system-defined value."
      },
      "hostnameOverride": {
        "type": "string",
        "description": "HostnameOverride specifies an explicit override for the pod's hostname as perceived by the pod."
      },
      "imagePullSecrets": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.LocalObjectReference"
        },
        "description": "ImagePullSecrets is an optional list of references to secrets in the same namespace to use for pulling any of the images used by this PodSpec."
      },
      "initContainers": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.Container"
        },
        "description": "List of initialization containers belonging to the pod."
      },
      "nodeName": {
        "type": "string",
        "description": "NodeName indicates in which node this pod is scheduled."
      },
      "nodeSelector": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "NodeSelector is a selector which must be true for the pod to fit on a node."
      },
      "os": {
        "ref": "io.k8s.api.core.v1.PodOS",
        "description": "Specifies the OS of the containers in the pod."
      },
      "overhead": {
        "type": "object",
        "additionalProperties": {
          "ref": "io.k8s.apimachinery.pkg.api.resource.Quantity"
        },
        "description": "Overhead represents the resource overhead associated with running a pod for a given RuntimeClass."
      },
      "preemptionPolicy": {
        "type": "string",
        "enum": [
          "Never",
          "PreemptLowerPriority"
        ],
        "description": "PreemptionPolicy is the Policy for preempting pods with lower priority."
      },
      "priority": {
        "type": "integer",
        "format": "int32",
        "description": "The priority value."
      },
      "priorityClassName": {
        "type": "string",
        "description": "If specified, indicates the pod's priority."
      },
      "readinessGates": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.PodReadinessGate"
        },
        "description": "If specified, all readiness gates will be evaluated for pod readiness."
      },
      "resourceClaims": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.PodResourceClaim"
        },
        "description": "ResourceClaims defines which ResourceClaims must be allocated and reserved before the Pod is allowed to start."
      },
      "resources": {
        "ref": "io.k8s.api.core.v1.ResourceRequirements",
        "description": "Resources is the total amount of CPU and Memory resources required by all containers in the pod."
      },
      "restartPolicy": {
        "type": "string",
        "enum": [
          "Always",
          "Never",
          "OnFailure"
        ],
        "description": "Restart policy for all containers within the pod."
      },
      "runtimeClassName": {
        "type": "string",
        "description": "RuntimeClassName refers to a RuntimeClass object in the node.k8s.io group, which should be used to run this pod."
      },
      "schedulerName": {
        "type": "string",
        "description": "If specified, the pod will be dispatched by specified scheduler."
      },
      "schedulingGates": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.PodSchedulingGate"
        },
        "description": "SchedulingGates is an opaque list of values that if specified will block scheduling the pod."
      },
      "schedulingGroup": {
        "ref": "io.k8s.api.core.v1.PodSchedulingGroup",
        "description": "SchedulingGroup provides a reference to the immediate scheduling runtime grouping object that this Pod belongs to."
      },
      "securityContext": {
        "ref": "io.k8s.api.core.v1.PodSecurityContext",
        "description": "SecurityContext holds pod-level security attributes and common container settings."
      },
      "serviceAccount": {
        "type": "string",
        "description": "DeprecatedServiceAccount is a deprecated alias for ServiceAccountName."
      },
      "serviceAccountName": {
        "type": "string",
        "description": "ServiceAccountName is the name of the ServiceAccount to use to run this pod."
      },
      "setHostnameAsFQDN": {
        "type": "boolean",
        "description": "If true the pod's hostname will be configured as the pod's FQDN, rather than the leaf name (the default)."
      },
      "shareProcessNamespace": {
        "type": "boolean",
        "description": "Share a single process namespace between all of the containers in a pod."
      },
      "subdomain": {
        "type": "string",
        "description": "If specified, the fully qualified Pod hostname will be \"<hostname>.<subdomain>.<pod namespace>.svc.<cluster domain>\"."
      },
      "terminationGracePeriodSeconds": {
        "type": "integer",
        "format": "int64",
        "description": "Optional duration in seconds the pod needs to terminate gracefully."
      },
      "tolerations": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.Toleration"
        },
        "description": "If specified, the pod's tolerations."
      },
      "topologySpreadConstraints": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.TopologySpreadConstraint"
        },
        "description": "TopologySpreadConstraints describes how a group of pods ought to spread across topology domains."
      },
      "volumes": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.Volume"
        },
        "description": "List of volumes that can be mounted by containers belonging to the pod."
      }
    },
    "required": [
      "containers"
    ]
  },
  "io.k8s.api.core.v1.PodTemplateSpec": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "properties": {
          "annotations": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Annotations is an unstructured key value map stored with a resource that may be set by external tools to store and retrieve arbitrary metadata."
          },
          "finalizers": {
            "type": "array",
            "items": {
              "type": "string"
            },
            "description": "Must be empty before the object is deleted from the registry."
          },
          "labels": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Map of string keys and values that can be used to organize and categorize (scope and select) objects."
          }
        },
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.core.v1.PodSpec",
        "description": "Specification of the desired behavior of the pod."
      }
    }
  },
  "io.k8s.api.core.v1.PortworxVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fSType represents the filesystem type to mount Must be a filesystem type supported by the host operating system."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly defaults to false (read/write)."
      },
      "volumeID": {
        "type": "string",
        "description": "volumeID uniquely identifies a Portworx volume"
      }
    },
    "required": [
      "volumeID"
    ]
  },
  "io.k8s.api.core.v1.PreferredSchedulingTerm": {
    "type": "object",
    "properties": {
      "preference": {
        "ref": "io.k8s.api.core.v1.NodeSelectorTerm",
        "description": "A node selector term, associated with the corresponding weight."
      },
      "weight": {
        "type": "integer",
        "format": "int32",
        "description": "Weight associated with matching the corresponding nodeSelectorTerm, in the range 1-100."
      }
    },
    "required": [
      "weight",
      "preference"
    ]
  },
  "io.k8s.api.core.v1.Probe": {
    "type": "object",
    "properties": {
      "exec": {
        "ref": "io.k8s.api.core.v1.ExecAction",
        "description": "Exec specifies a command to execute in the container."
      },
      "failureThreshold": {
        "type": "integer",
        "format": "int32",
        "description": "Minimum consecutive failures for the probe to be considered failed after having succeeded."
      },
      "grpc": {
        "ref": "io.k8s.api.core.v1.GRPCAction",
        "description": "GRPC specifies a GRPC HealthCheckRequest."
      },
      "httpGet": {
        "ref": "io.k8s.api.core.v1.HTTPGetAction",
        "description": "HTTPGet specifies an HTTP GET request to perform."
      },
      "initialDelaySeconds": {
        "type": "integer",
        "format": "int32",
        "description": "Number of seconds after the container has started before liveness probes are initiated."
      },
      "periodSeconds": {
        "type": "integer",
        "format": "int32",
        "description": "How often (in seconds) to perform the probe."
      },
      "successThreshold": {
        "type": "integer",
        "format": "int32",
        "description": "Minimum consecutive successes for the probe to be considered successful after having failed."
      },
      "tcpSocket": {
        "ref": "io.k8s.api.core.v1.TCPSocketAction",
        "description": "TCPSocket specifies a connection to a TCP port."
      },
      "terminationGracePeriodSeconds": {
        "type": "integer",
        "format": "int64",
        "description": "Optional duration in seconds the pod needs to terminate gracefully upon probe failure."
      },
      "timeoutSeconds": {
        "type": "integer",
        "format": "int32",
        "description": "Number of seconds after which the probe times out."
      }
    }
  },
  "io.k8s.api.core.v1.ProjectedVolumeSource": {
    "type": "object",
    "properties": {
      "defaultMode": {
        "type": "integer",
        "format": "int32",
        "description": "defaultMode are the mode bits used to set permissions on created files by default."
      },
      "defaultUser": {
        "type": "integer",
        "format": "int64",
        "description": "defaultUser is Optional: The owner UID of the created files by default."
      },
      "sources": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.VolumeProjection"
        },
        "description": "sources is the list of volume projections."
      }
    }
  },
  "io.k8s.api.core.v1.QuobyteVolumeSource": {
    "type": "object",
    "properties": {
      "group": {
        "type": "string",
        "description": "group to map volume access to Default is no group"
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the Quobyte volume to be mounted with read-only permissions."
      },
      "registry": {
        "type": "string",
        "description": "registry represents a single or multiple Quobyte Registry services specified as a string as host:port pair (multiple entries are separated with commas) which acts as the central registry for volumes"
      },
      "tenant": {
        "type": "string",
        "description": "tenant owning the given Quobyte volume in the Backend Used with dynamically provisioned Quobyte volumes, value is set by the plugin"
      },
      "user": {
        "type": "string",
        "description": "user to map volume access to Defaults to serivceaccount user"
      },
      "volume": {
        "type": "string",
        "description": "volume is a string that references an already created Quobyte volume by name."
      }
    },
    "required": [
      "registry",
      "volume"
    ]
  },
  "io.k8s.api.core.v1.RBDPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type of the volume that you want to mount."
      },
      "image": {
        "type": "string",
        "description": "image is the rados image name."
      },
      "keyring": {
        "type": "string",
        "description": "keyring is the path to key ring for RBDUser."
      },
      "monitors": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "monitors is a collection of Ceph monitors."
      },
      "pool": {
        "type": "string",
        "description": "pool is the rados pool name."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the ReadOnly setting in VolumeMounts."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "secretRef is name of the authentication secret for RBDUser."
      },
      "user": {
        "type": "string",
        "description": "user is the rados user name."
      }
    },
    "required": [
      "monitors",
      "image"
    ]
  },
  "io.k8s.api.core.v1.RBDVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type of the volume that you want to mount."
      },
      "image": {
        "type": "string",
        "description": "image is the rados image name."
      },
      "keyring": {
        "type": "string",
        "description": "keyring is the path to key ring for RBDUser."
      },
      "monitors": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "monitors is a collection of Ceph monitors."
      },
      "pool": {
        "type": "string",
        "description": "pool is the rados pool name."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly here will force the ReadOnly setting in VolumeMounts."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.LocalObjectReference",
        "description": "secretRef is name of the authentication secret for RBDUser."
      },
      "user": {
        "type": "string",
        "description": "user is the rados user name."
      }
    },
    "required": [
      "monitors",
      "image"
    ]
  },
  "io.k8s.api.core.v1.ResourceClaim": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name must match the name of one entry in pod.spec.resourceClaims of the Pod where this field is used."
      },
      "request": {
        "type": "string",
        "description": "Request is the name chosen for a request in the referenced claim."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.core.v1.ResourceFieldSelector": {
    "type": "object",
    "properties": {
      "containerName": {
        "type": "string",
        "description": "Container name: required for volumes, optional for env vars"
      },
      "divisor": {
        "ref": "io.k8s.apimachinery.pkg.api.resource.Quantity",
        "description": "Specifies the output format of the exposed resources, defaults to \"1\""
      },
      "resource": {
        "type": "string",
        "description": "Required: resource to select"
      }
    },
    "required": [
      "resource"
    ]
  },
  "io.k8s.api.core.v1.ResourceRequirements": {
    "type": "object",
    "properties": {
      "claims": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.ResourceClaim"
        },
        "description": "Claims lists the names of resources, defined in spec.resourceClaims, that are used by this container."
      },
      "limits": {
        "type": "object",
        "additionalProperties": {
          "ref": "io.k8s.apimachinery.pkg.api.resource.Quantity"
        },
        "description": "Limits describes the maximum amount of compute resources allowed."
      },
      "requests": {
        "type": "object",
        "additionalProperties": {
          "ref": "io.k8s.apimachinery.pkg.api.resource.Quantity"
        },
        "description": "Requests describes the minimum amount of compute resources required."
      }
    }
  },
  "io.k8s.api.core.v1.SELinuxOptions": {
    "type": "object",
    "properties": {
      "level": {
        "type": "string",
        "description": "Level is SELinux level label that applies to the container."
      },
      "role": {
        "type": "string",
        "description": "Role is a SELinux role label that applies to the container."
      },
      "type": {
        "type": "string",
        "description": "Type is a SELinux type label that applies to the container."
      },
      "user": {
        "type": "string",
        "description": "User is a SELinux user label that applies to the container."
      }
    }
  },
  "io.k8s.api.core.v1.ScaleIOPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "gateway": {
        "type": "string",
        "description": "gateway is the host address of the ScaleIO API Gateway."
      },
      "protectionDomain": {
        "type": "string",
        "description": "protectionDomain is the name of the ScaleIO Protection Domain for the configured storage."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly defaults to false (read/write)."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.SecretReference",
        "description": "secretRef references to the secret for ScaleIO user and other sensitive information."
      },
      "sslEnabled": {
        "type": "boolean",
        "description": "sslEnabled is the flag to enable/disable SSL communication with Gateway, default false"
      },
      "storageMode": {
        "type": "string",
        "description": "storageMode indicates whether the storage for a volume should be ThickProvisioned or ThinProvisioned."
      },
      "storagePool": {
        "type": "string",
        "description": "storagePool is the ScaleIO Storage Pool associated with the protection domain."
      },
      "system": {
        "type": "string",
        "description": "system is the name of the storage system as configured in ScaleIO."
      },
      "volumeName": {
        "type": "string",
        "description": "volumeName is the name of a volume already created in the ScaleIO system that is associated with this volume source."
      }
    },
    "required": [
      "gateway",
      "system",
      "secretRef"
    ]
  },
  "io.k8s.api.core.v1.ScaleIOVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "gateway": {
        "type": "string",
        "description": "gateway is the host address of the ScaleIO API Gateway."
      },
      "protectionDomain": {
        "type": "string",
        "description": "protectionDomain is the name of the ScaleIO Protection Domain for the configured storage."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly Defaults to false (read/write)."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.LocalObjectReference",
        "description": "secretRef references to the secret for ScaleIO user and other sensitive information."
      },
      "sslEnabled": {
        "type": "boolean",
        "description": "sslEnabled Flag enable/disable SSL communication with Gateway, default false"
      },
      "storageMode": {
        "type": "string",
        "description": "storageMode indicates whether the storage for a volume should be ThickProvisioned or ThinProvisioned."
      },
      "storagePool": {
        "type": "string",
        "description": "storagePool is the ScaleIO Storage Pool associated with the protection domain."
      },
      "system": {
        "type": "string",
        "description": "system is the name of the storage system as configured in ScaleIO."
      },
      "volumeName": {
        "type": "string",
        "description": "volumeName is the name of a volume already created in the ScaleIO system that is associated with this volume source."
      }
    },
    "required": [
      "gateway",
      "system",
      "secretRef"
    ]
  },
  "io.k8s.api.core.v1.SeccompProfile": {
    "type": "object",
    "properties": {
      "localhostProfile": {
        "type": "string",
        "description": "localhostProfile indicates a profile defined in a file on the node should be used."
      },
      "type": {
        "type": "string",
        "enum": [
          "Localhost",
          "RuntimeDefault",
          "Unconfined"
        ],
        "description": "type indicates which kind of seccomp profile will be applied."
      }
    },
    "required": [
      "type"
    ]
  },
  "io.k8s.api.core.v1.Secret": {
    "type": "object",
    "properties": {
      "data": {
        "type": "object",
        "additionalProperties": {
          "type": "string",
          "format": "byte"
        },
        "description": "The serialized form of the secret data is a base64 encoded string, representing the arbitrary (possibly non-string) data value here."
      },
      "immutable": {
        "type": "boolean",
        "description": "Immutable, if set to true, ensures that data stored in the Secret cannot be updated (only object metadata can be modified)."
      },
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      },
      "stringData": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "stringData allows specifying non-binary secret data in string form."
      },
      "type": {
        "type": "string",
        "description": "Used to facilitate programmatic handling of secret data."
      }
    }
  },
  "io.k8s.api.core.v1.SecretEnvSource": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "optional": {
        "type": "boolean",
        "description": "Specify whether the Secret must be defined"
      }
    }
  },
  "io.k8s.api.core.v1.SecretKeySelector": {
    "type": "object",
    "properties": {
      "key": {
        "type": "string",
        "description": "The key of the secret to select from."
      },
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "optional": {
        "type": "boolean",
        "description": "Specify whether the Secret or its key must be defined"
      }
    },
    "required": [
      "key"
    ]
  },
  "io.k8s.api.core.v1.SecretProjection": {
    "type": "object",
    "properties": {
      "items": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.KeyToPath"
        },
        "description": "items if unspecified, each key-value pair in the Data field of the referenced Secret will be projected into the volume as a file whose name is the key and content is the value."
      },
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "optional": {
        "type": "boolean",
        "description": "optional field specify whether the Secret or its key must be defined"
      }
    }
  },
  "io.k8s.api.core.v1.SecretReference": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "name is unique within a namespace to reference a secret resource."
      },
      "namespace": {
        "type": "string",
        "description": "namespace defines the space within which the secret name must be unique."
      }
    }
  },
  "io.k8s.api.core.v1.SecretVolumeSource": {
    "type": "object",
    "properties": {
      "defaultMode": {
        "type": "integer",
        "format": "int32",
        "description": "defaultMode is Optional: mode bits used to set permissions on created files by default."
      },
      "defaultUser": {
        "type": "integer",
        "format": "int64",
        "description": "defaultUser is Optional: The owner UID of the created files by default."
      },
      "items": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.KeyToPath"
        },
        "description": "items If unspecified, each key-value pair in the Data field of the referenced Secret will be projected into the volume as a file whose name is the key and content is the value."
      },
      "optional": {
        "type": "boolean",
        "description": "optional field specify whether the Secret or its keys must be defined"
      },
      "secretName": {
        "type": "string",
        "description": "secretName is the name of the secret in the pod's namespace to use."
      }
    }
  },
  "io.k8s.api.core.v1.SecurityContext": {
    "type": "object",
    "properties": {
      "allowPrivilegeEscalation": {
        "type": "boolean",
        "description": "AllowPrivilegeEscalation controls whether a process can gain more privileges than its parent process."
      },
      "appArmorProfile": {
        "ref": "io.k8s.api.core.v1.AppArmorProfile",
        "description": "appArmorProfile is the AppArmor options to use by this container."
      },
      "capabilities": {
        "ref": "io.k8s.api.core.v1.Capabilities",
        "description": "The capabilities to add/drop when running containers."
      },
      "privileged": {
        "type": "boolean",
        "description": "Run container in privileged mode."
      },
      "procMount": {
        "type": "string",
        "enum": [
          "Default",
          "Unmasked"
        ],
        "description": "procMount denotes the type of proc mount to use for the containers."
      },
      "readOnlyRootFilesystem": {
        "type": "boolean",
        "description": "Whether this container has a read-only root filesystem."
      },
      "runAsGroup": {
        "type": "integer",
        "format": "int64",
        "description": "The GID to run the entrypoint of the container process."
      },
      "runAsNonRoot": {
        "type": "boolean",
        "description": "Indicates that the container must run as a non-root user."
      },
      "runAsUser": {
        "type": "integer",
        "format": "int64",
        "description": "The UID to run the entrypoint of the container process."
      },
      "seLinuxOptions": {
        "ref": "io.k8s.api.core.v1.SELinuxOptions",
        "description": "The SELinux context to be applied to the container."
      },
      "seccompProfile": {
        "ref": "io.k8s.api.core.v1.SeccompProfile",
        "description": "The seccomp options to use by this container."
      },
      "windowsOptions": {
        "ref": "io.k8s.api.core.v1.WindowsSecurityContextOptions",
        "description": "The Windows specific settings applied to all containers."
      }
    }
  },
  "io.k8s.api.core.v1.Service": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "Standard object's metadata."
      },
      "spec": {
        "ref": "io.k8s.api.core.v1.ServiceSpec",
        "description": "Spec defines the behavior of a service."
      }
    }
  },
  "io.k8s.api.core.v1.ServiceAccountTokenProjection": {
    "type": "object",
    "properties": {
      "audience": {
        "type": "string",
        "description": "audience is the intended audience of the token."
      },
      "expirationSeconds": {
        "type": "integer",
        "format": "int64",
        "description": "expirationSeconds is the requested duration of validity of the service account token."
      },
      "path": {
        "type": "string",
        "description": "path is the path relative to the mount point of the file to project the token into."
      },
      "user": {
        "type": "integer",
        "format": "int64",
        "description": "user is Optional: The owner UID of the created file."
      }
    },
    "required": [
      "path"
    ]
  },
  "io.k8s.api.core.v1.ServicePort": {
    "type": "object",
    "properties": {
      "appProtocol": {
        "type": "string",
        "description": "The application protocol for this port."
      },
      "name": {
        "type": "string",
        "description": "The name of this port within the service."
      },
      "nodePort": {
        "type": "integer",
        "format": "int32",
        "description": "The port on each node on which this service is exposed when type is NodePort or LoadBalancer."
      },
      "port": {
        "type": "integer",
        "format": "int32",
        "description": "The port that will be exposed by this service."
      },
      "protocol": {
        "type": "string",
        "enum": [
          "SCTP",
          "TCP",
          "UDP"
        ],
        "description": "The IP protocol for this port."
      },
      "targetPort": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "Number or name of the port to access on the pods targeted by the service."
      }
    },
    "required": [
      "port"
    ]
  },
  "io.k8s.api.core.v1.ServiceSpec": {
    "type": "object",
    "properties": {
      "allocateLoadBalancerNodePorts": {
        "type": "boolean",
        "description": "allocateLoadBalancerNodePorts defines if NodePorts will be automatically allocated for services with type LoadBalancer."
      },
      "clusterIP": {
        "type": "string",
        "description": "clusterIP is the IP address of the service and is usually assigned randomly."
      },
      "clusterIPs": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "ClusterIPs is a list of IP addresses assigned to this service, and are usually assigned randomly."
      },
      "externalIPs": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "externalIPs is a list of IP addresses for which nodes in the cluster will also accept traffic for this service."
      },
      "externalName": {
        "type": "string",
        "description": "externalName is the external reference that discovery mechanisms will return as an alias for this service (e.g. a DNS CNAME record)."
      },
      "externalTrafficPolicy": {
        "type": "string",
        "enum": [
          "Cluster",
          "Local"
        ],
        "description": "externalTrafficPolicy describes how nodes distribute service traffic they receive on one of the Service's \"externally-facing\" addresses (NodePorts, ExternalIPs, and LoadBalancer IPs)."
      },
      "healthCheckNodePort": {
        "type": "integer",
        "format": "int32",
        "description": "healthCheckNodePort specifies the healthcheck nodePort for the service."
      },
      "internalTrafficPolicy": {
        "type": "string",
        "enum": [
          "Cluster",
          "Local"
        ],
        "description": "InternalTrafficPolicy describes how nodes distribute service traffic they receive on the ClusterIP."
      },
      "ipFamilies": {
        "type": "array",
        "items": {
          "type": "string",
          "enum": [
            "",
            "IPv4",
            "IPv6"
          ]
        },
        "description": "IPFamilies is a list of IP families (e.g. IPv4, IPv6) assigned to this service."
      },
      "ipFamilyPolicy": {
        "type": "string",
        "enum": [
          "PreferDualStack",
          "RequireDualStack",
          "SingleStack"
        ],
        "description": "IPFamilyPolicy represents the dual-stack-ness requested or required by this Service."
      },
      "loadBalancerClass": {
        "type": "string",
        "description": "loadBalancerClass is the class of the load balancer implementation this Service belongs to."
      },
      "loadBalancerIP": {
        "type": "string",
        "description": "Only applies to Service Type: LoadBalancer."
      },
      "loadBalancerSourceRanges": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "If specified and supported by the platform, this will restrict traffic through the cloud-provider load-balancer will be restricted to the specified client IPs."
      },
      "ports": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.ServicePort"
        },
        "description": "The list of ports that are exposed by this service."
      },
      "publishNotReadyAddresses": {
        "type": "boolean",
        "description": "publishNotReadyAddresses indicates that any agent which deals with endpoints for this Service should disregard any indications of ready/not-ready."
      },
      "selector": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "Route service traffic to pods with label keys and values matching this selector."
      },
      "sessionAffinity": {
        "type": "string",
        "enum": [
          "ClientIP",
          "None"
        ],
        "description": "Supports \"ClientIP\" and \"None\"."
      },
      "sessionAffinityConfig": {
        "ref": "io.k8s.api.core.v1.SessionAffinityConfig",
        "description": "sessionAffinityConfig contains the configurations of session affinity."
      },
      "trafficDistribution": {
        "type": "string",
        "description": "TrafficDistribution offers a way to express preferences for how traffic is distributed to Service endpoints."
      },
      "type": {
        "type": "string",
        "enum": [
          "ClusterIP",
          "ExternalName",
          "LoadBalancer",
          "NodePort"
        ],
        "description": "type determines how the Service is exposed."
      }
    }
  },
  "io.k8s.api.core.v1.SessionAffinityConfig": {
    "type": "object",
    "properties": {
      "clientIP": {
        "ref": "io.k8s.api.core.v1.ClientIPConfig",
        "description": "clientIP contains the configurations of Client IP based session affinity."
      }
    }
  },
  "io.k8s.api.core.v1.SleepAction": {
    "type": "object",
    "properties": {
      "seconds": {
        "type": "integer",
        "format": "int64",
        "description": "Seconds is the number of seconds to sleep."
      }
    },
    "required": [
      "seconds"
    ]
  },
  "io.k8s.api.core.v1.StorageOSPersistentVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly defaults to false (read/write)."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.ObjectReference",
        "description": "secretRef specifies the secret to use for obtaining the StorageOS API credentials."
      },
      "volumeName": {
        "type": "string",
        "description": "volumeName is the human-readable name of the StorageOS volume."
      },
      "volumeNamespace": {
        "type": "string",
        "description": "volumeNamespace specifies the scope of the volume within StorageOS."
      }
    }
  },
  "io.k8s.api.core.v1.StorageOSVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is the filesystem type to mount."
      },
      "readOnly": {
        "type": "boolean",
        "description": "readOnly defaults to false (read/write)."
      },
      "secretRef": {
        "ref": "io.k8s.api.core.v1.LocalObjectReference",
        "description": "secretRef specifies the secret to use for obtaining the StorageOS API credentials."
      },
      "volumeName": {
        "type": "string",
        "description": "volumeName is the human-readable name of the StorageOS volume."
      },
      "volumeNamespace": {
        "type": "string",
        "description": "volumeNamespace specifies the scope of the volume within StorageOS."
      }
    }
  },
  "io.k8s.api.core.v1.Sysctl": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "Name of a property to set"
      },
      "value": {
        "type": "string",
        "description": "Value of a property to set"
      }
    },
    "required": [
      "name",
      "value"
    ]
  },
  "io.k8s.api.core.v1.TCPSocketAction": {
    "type": "object",
    "properties": {
      "host": {
        "type": "string",
        "description": "Optional: Host name to connect to, defaults to the pod IP."
      },
      "port": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "Number or name of the port to access on the container."
      }
    },
    "required": [
      "port"
    ]
  },
  "io.k8s.api.core.v1.Toleration": {
    "type": "object",
    "properties": {
      "effect": {
        "type": "string",
        "enum": [
          "NoExecute",
          "NoSchedule",
          "PreferNoSchedule"
        ],
        "description": "Effect indicates the taint effect to match."
      },
      "key": {
        "type": "string",
        "description": "Key is the taint key that the toleration applies to."
      },
      "operator": {
        "type": "string",
        "enum": [
          "Equal",
          "Exists",
          "Gt",
          "Lt"
        ],
        "description": "Operator represents a key's relationship to the value."
      },
      "tolerationSeconds": {
        "type": "integer",
        "format": "int64",
        "description": "TolerationSeconds represents the period of time the toleration (which must be of effect NoExecute, otherwise this field is ignored) tolerates the taint."
      },
      "value": {
        "type": "string",
        "description": "Value is the taint value the toleration matches to."
      }
    }
  },
  "io.k8s.api.core.v1.TopologySelectorLabelRequirement": {
    "type": "object",
    "properties": {
      "key": {
        "type": "string",
        "description": "The label key that the selector applies to."
      },
      "values": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "An array of string values."
      }
    },
    "required": [
      "key",
      "values"
    ]
  },
  "io.k8s.api.core.v1.TopologySelectorTerm": {
    "type": "object",
    "properties": {
      "matchLabelExpressions": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.TopologySelectorLabelRequirement"
        },
        "description": "A list of topology selector requirements by labels."
      }
    }
  },
  "io.k8s.api.core.v1.TopologySpreadConstraint": {
    "type": "object",
    "properties": {
      "labelSelector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "LabelSelector is used to find matching pods."
      },
      "matchLabelKeys": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "MatchLabelKeys is a set of pod label keys to select the pods over which spreading will be calculated."
      },
      "maxSkew": {
        "type": "integer",
        "format": "int32",
        "description": "MaxSkew describes the degree to which pods may be unevenly distributed."
      },
      "minDomains": {
        "type": "integer",
        "format": "int32",
        "description": "MinDomains indicates a minimum number of eligible domains."
      },
      "nodeAffinityPolicy": {
        "type": "string",
        "enum": [
          "Honor",
          "Ignore"
        ],
        "description": "NodeAffinityPolicy indicates how we will treat Pod's nodeAffinity/nodeSelector when calculating pod topology spread skew."
      },
      "nodeTaintsPolicy": {
        "type": "string",
        "enum": [
          "Honor",
          "Ignore"
        ],
        "description": "NodeTaintsPolicy indicates how we will treat node taints when calculating pod topology spread skew."
      },
      "topologyKey": {
        "type": "string",
        "description": "TopologyKey is the key of node labels."
      },
      "whenUnsatisfiable": {
        "type": "string",
        "enum": [
          "DoNotSchedule",
          "ScheduleAnyway"
        ],
        "description": "WhenUnsatisfiable indicates how to deal with a pod if it doesn't satisfy the spread constraint."
      }
    },
    "required": [
      "maxSkew",
      "topologyKey",
      "whenUnsatisfiable"
    ]
  },
  "io.k8s.api.core.v1.TypedLocalObjectReference": {
    "type": "object",
    "properties": {
      "apiGroup": {
        "type": "string",
        "description": "APIGroup is the group for the resource being referenced."
      },
      "kind": {
        "type": "string",
        "description": "Kind is the type of resource being referenced"
      },
      "name": {
        "type": "string",
        "description": "Name is the name of resource being referenced"
      }
    },
    "required": [
      "kind",
      "name"
    ]
  },
  "io.k8s.api.core.v1.TypedObjectReference": {
    "type": "object",
    "properties": {
      "apiGroup": {
        "type": "string",
        "description": "APIGroup is the group for the resource being referenced."
      },
      "kind": {
        "type": "string",
        "description": "Kind is the type of resource being referenced"
      },
      "name": {
        "type": "string",
        "description": "Name is the name of resource being referenced"
      },
      "namespace": {
        "type": "string",
        "description": "Note that when a namespace is specified, a gateway.networking.k8s.io/ReferenceGrant object is required in the referent namespace to allow that namespace's owner to accept the reference."
      }
    },
    "required": [
      "kind",
      "name"
    ]
  },
  "io.k8s.api.core.v1.Volume": {
    "type": "object",
    "properties": {
      "awsElasticBlockStore": {
        "ref": "io.k8s.api.core.v1.AWSElasticBlockStoreVolumeSource",
        "description": "awsElasticBlockStore represents an AWS Disk resource that is attached to a kubelet's host machine and then exposed to the pod."
      },
      "azureDisk": {
        "ref": "io.k8s.api.core.v1.AzureDiskVolumeSource",
        "description": "azureDisk represents an Azure Data Disk mount on the host and bind mount to the pod."
      },
      "azureFile": {
        "ref": "io.k8s.api.core.v1.AzureFileVolumeSource",
        "description": "azureFile represents an Azure File Service mount on the host and bind mount to the pod."
      },
      "cephfs": {
        "ref": "io.k8s.api.core.v1.CephFSVolumeSource",
        "description": "cephFS represents a Ceph FS mount on the host that shares a pod's lifetime."
      },
      "cinder": {
        "ref": "io.k8s.api.core.v1.CinderVolumeSource",
        "description": "cinder represents a cinder volume attached and mounted on kubelets host machine."
      },
      "configMap": {
        "ref": "io.k8s.api.core.v1.ConfigMapVolumeSource",
        "description": "configMap represents a configMap that should populate this volume"
      },
      "csi": {
        "ref": "io.k8s.api.core.v1.CSIVolumeSource",
        "description": "csi (Container Storage Interface) represents ephemeral storage that is handled by certain external CSI drivers."
      },
      "downwardAPI": {
        "ref": "io.k8s.api.core.v1.DownwardAPIVolumeSource",
        "description": "downwardAPI represents downward API about the pod that should populate this volume"
      },
      "emptyDir": {
        "ref": "io.k8s.api.core.v1.EmptyDirVolumeSource",
        "description": "emptyDir represents a temporary directory that shares a pod's lifetime."
      },
      "ephemeral": {
        "ref": "io.k8s.api.core.v1.EphemeralVolumeSource",
        "description": "ephemeral represents a volume that is handled by a cluster storage driver."
      },
      "fc": {
        "ref": "io.k8s.api.core.v1.FCVolumeSource",
        "description": "fc represents a Fibre Channel resource that is attached to a kubelet's host machine and then exposed to the pod."
      },
      "flexVolume": {
        "ref": "io.k8s.api.core.v1.FlexVolumeSource",
        "description": "flexVolume represents a generic volume resource that is provisioned/attached using an exec based plugin."
      },
      "flocker": {
        "ref": "io.k8s.api.core.v1.FlockerVolumeSource",
        "description": "flocker represents a Flocker volume attached to a kubelet's host machine."
      },
      "gcePersistentDisk": {
        "ref": "io.k8s.api.core.v1.GCEPersistentDiskVolumeSource",
        "description": "gcePersistentDisk represents a GCE Disk resource that is attached to a kubelet's host machine and then exposed to the pod."
      },
      "gitRepo": {
        "ref": "io.k8s.api.core.v1.GitRepoVolumeSource",
        "description": "gitRepo represents a git repository at a particular revision."
      },
      "glusterfs": {
        "ref": "io.k8s.api.core.v1.GlusterfsVolumeSource",
        "description": "glusterfs represents a Glusterfs mount on the host that shares a pod's lifetime."
      },
      "hostPath": {
        "ref": "io.k8s.api.core.v1.HostPathVolumeSource",
        "description": "hostPath represents a pre-existing file or directory on the host machine that is directly exposed to the container."
      },
      "image": {
        "ref": "io.k8s.api.core.v1.ImageVolumeSource",
        "description": "image represents an OCI object (a container image or artifact) pulled and mounted on the kubelet's host machine."
      },
      "iscsi": {
        "ref": "io.k8s.api.core.v1.ISCSIVolumeSource",
        "description": "iscsi represents an ISCSI Disk resource that is attached to a kubelet's host machine and then exposed to the pod."
      },
      "name": {
        "type": "string",
        "description": "name of the volume."
      },
      "nfs": {
        "ref": "io.k8s.api.core.v1.NFSVolumeSource",
        "description": "nfs represents an NFS mount on the host that shares a pod's lifetime"
      },
      "persistentVolumeClaim": {
        "ref": "io.k8s.api.core.v1.PersistentVolumeClaimVolumeSource",
        "description": "persistentVolumeClaimVolumeSource represents a reference to a PersistentVolumeClaim in the same namespace."
      },
      "photonPersistentDisk": {
        "ref": "io.k8s.api.core.v1.PhotonPersistentDiskVolumeSource",
        "description": "photonPersistentDisk represents a PhotonController persistent disk attached and mounted on kubelets host machine."
      },
      "portworxVolume": {
        "ref": "io.k8s.api.core.v1.PortworxVolumeSource",
        "description": "portworxVolume represents a portworx volume attached and mounted on kubelets host machine."
      },
      "projected": {
        "ref": "io.k8s.api.core.v1.ProjectedVolumeSource",
        "description": "projected items for all in one resources secrets, configmaps, and downward API"
      },
      "quobyte": {
        "ref": "io.k8s.api.core.v1.QuobyteVolumeSource",
        "description": "quobyte represents a Quobyte mount on the host that shares a pod's lifetime."
      },
      "rbd": {
        "ref": "io.k8s.api.core.v1.RBDVolumeSource",
        "description": "rbd represents a Rados Block Device mount on the host that shares a pod's lifetime."
      },
      "scaleIO": {
        "ref": "io.k8s.api.core.v1.ScaleIOVolumeSource",
        "description": "scaleIO represents a ScaleIO persistent volume attached and mounted on Kubernetes nodes."
      },
      "secret": {
        "ref": "io.k8s.api.core.v1.SecretVolumeSource",
        "description": "secret represents a secret that should populate this volume."
      },
      "storageos": {
        "ref": "io.k8s.api.core.v1.StorageOSVolumeSource",
        "description": "storageOS represents a StorageOS volume attached and mounted on Kubernetes nodes."
      },
      "vsphereVolume": {
        "ref": "io.k8s.api.core.v1.VsphereVirtualDiskVolumeSource",
        "description": "vsphereVolume represents a vSphere volume attached and mounted on kubelets host machine."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.core.v1.VolumeDevice": {
    "type": "object",
    "properties": {
      "devicePath": {
        "type": "string",
        "description": "devicePath is the path inside of the container that the device will be mapped to."
      },
      "name": {
        "type": "string",
        "description": "name must match the name of a persistentVolumeClaim in the pod"
      }
    },
    "required": [
      "name",
      "devicePath"
    ]
  },
  "io.k8s.api.core.v1.VolumeMount": {
    "type": "object",
    "properties": {
      "bindMountOptions": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "bindMountOptions is the list of additional bind mount options to apply when mounting this volume into the container."
      },
      "mountPath": {
        "type": "string",
        "description": "Path within the container at which the volume should be mounted."
      },
      "mountPropagation": {
        "type": "string",
        "enum": [
          "Bidirectional",
          "HostToContainer",
          "None"
        ],
        "description": "mountPropagation determines how mounts are propagated from the host to container and the other way around."
      },
      "name": {
        "type": "string",
        "description": "This must match the Name of a Volume."
      },
      "readOnly": {
        "type": "boolean",
        "description": "Mounted read-only if true, read-write otherwise (false or unspecified)."
      },
      "recursiveReadOnly": {
        "type": "string",
        "description": "RecursiveReadOnly specifies whether read-only mounts should be handled recursively."
      },
      "subPath": {
        "type": "string",
        "description": "Path within the volume from which the container's volume should be mounted."
      },
      "subPathExpr": {
        "type": "string",
        "description": "Expanded path within the volume from which the container's volume should be mounted."
      }
    },
    "required": [
      "name",
      "mountPath"
    ]
  },
  "io.k8s.api.core.v1.VolumeNodeAffinity": {
    "type": "object",
    "properties": {
      "required": {
        "ref": "io.k8s.api.core.v1.NodeSelector",
        "description": "required specifies hard node constraints that must be met."
      }
    }
  },
  "io.k8s.api.core.v1.VolumeProjection": {
    "type": "object",
    "properties": {
      "clusterTrustBundle": {
        "ref": "io.k8s.api.core.v1.ClusterTrustBundleProjection",
        "description": "ClusterTrustBundle allows a pod to access the `.spec.trustBundle` field of ClusterTrustBundle objects in an auto-updating file."
      },
      "configMap": {
        "ref": "io.k8s.api.core.v1.ConfigMapProjection",
        "description": "configMap information about the configMap data to project"
      },
      "downwardAPI": {
        "ref": "io.k8s.api.core.v1.DownwardAPIProjection",
        "description": "downwardAPI information about the downwardAPI data to project"
      },
      "podCertificate": {
        "ref": "io.k8s.api.core.v1.PodCertificateProjection",
        "description": "Projects an auto-rotating credential bundle (private key and certificate chain) that the pod can use either as a TLS client or server."
      },
      "secret": {
        "ref": "io.k8s.api.core.v1.SecretProjection",
        "description": "secret information about the secret data to project"
      },
      "serviceAccountToken": {
        "ref": "io.k8s.api.core.v1.ServiceAccountTokenProjection",
        "description": "serviceAccountToken is information about the serviceAccountToken data to project"
      }
    }
  },
  "io.k8s.api.core.v1.VolumeResourceRequirements": {
    "type": "object",
    "properties": {
      "limits": {
        "type": "object",
        "additionalProperties": {
          "ref": "io.k8s.apimachinery.pkg.api.resource.Quantity"
        },
        "description": "Limits describes the maximum amount of compute resources allowed."
      },
      "requests": {
        "type": "object",
        "additionalProperties": {
          "ref": "io.k8s.apimachinery.pkg.api.resource.Quantity"
        },
        "description": "Requests describes the minimum amount of compute resources required."
      }
    }
  },
  "io.k8s.api.core.v1.VsphereVirtualDiskVolumeSource": {
    "type": "object",
    "properties": {
      "fsType": {
        "type": "string",
        "description": "fsType is filesystem type to mount."
      },
      "storagePolicyID": {
        "type": "string",
        "description": "storagePolicyID is the storage Policy Based Management (SPBM) profile ID associated with the StoragePolicyName."
      },
      "storagePolicyName": {
        "type": "string",
        "description": "storagePolicyName is the storage Policy Based Management (SPBM) profile name."
      },
      "volumePath": {
        "type": "string",
        "description": "volumePath is the path that identifies vSphere volume vmdk"
      }
    },
    "required": [
      "volumePath"
    ]
  },
  "io.k8s.api.core.v1.WeightedPodAffinityTerm": {
    "type": "object",
    "properties": {
      "podAffinityTerm": {
        "ref": "io.k8s.api.core.v1.PodAffinityTerm",
        "description": "Required."
      },
      "weight": {
        "type": "integer",
        "format": "int32",
        "description": "weight associated with matching the corresponding podAffinityTerm, in the range 1-100."
      }
    },
    "required": [
      "weight",
      "podAffinityTerm"
    ]
  },
  "io.k8s.api.core.v1.WindowsSecurityContextOptions": {
    "type": "object",
    "properties": {
      "gmsaCredentialSpec": {
        "type": "string",
        "description": "the contents of the GMSA credential spec named by the GMSACredentialSpecName field."
      },
      "gmsaCredentialSpecName": {
        "type": "string",
        "description": "GMSACredentialSpecName is the name of the GMSA credential spec to use."
      },
      "hostProcess": {
        "type": "boolean",
        "description": "HostProcess determines if a container should be run as a 'Host Process' container."
      },
      "runAsUserName": {
        "type": "string",
        "description": "The UserName in Windows to run the entrypoint of the container process."
      }
    }
  },
  "io.k8s.api.networking.v1.HTTPIngressPath": {
    "type": "object",
    "properties": {
      "backend": {
        "ref": "io.k8s.api.networking.v1.IngressBackend",
        "description": "backend defines the referenced service endpoint to which the traffic will be forwarded to."
      },
      "path": {
        "type": "string",
        "description": "path is matched against the path of an incoming request."
      },
      "pathType": {
        "type": "string",
        "enum": [
          "Exact",
          "ImplementationSpecific",
          "Prefix"
        ],
        "description": "pathType determines the interpretation of the path matching."
      }
    },
    "required": [
      "pathType",
      "backend"
    ]
  },
  "io.k8s.api.networking.v1.HTTPIngressRuleValue": {
    "type": "object",
    "properties": {
      "paths": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.HTTPIngressPath"
        },
        "description": "paths is a collection of paths that map requests to backends."
      }
    },
    "required": [
      "paths"
    ]
  },
  "io.k8s.api.networking.v1.IPBlock": {
    "type": "object",
    "properties": {
      "cidr": {
        "type": "string",
        "description": "cidr is a string representing the IPBlock Valid examples are \"192.168.1.0/24\" or \"2001:db8::/64\""
      },
      "except": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "except is a slice of CIDRs that should not be included within an IPBlock Valid examples are \"192.168.1.0/24\" or \"2001:db8::/64\" Except values will be rejected if they are outside the cidr range"
      }
    },
    "required": [
      "cidr"
    ]
  },
  "io.k8s.api.networking.v1.Ingress": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "metadata is the standard object metadata."
      },
      "spec": {
        "ref": "io.k8s.api.networking.v1.IngressSpec",
        "description": "spec is the desired state of the Ingress."
      }
    }
  },
  "io.k8s.api.networking.v1.IngressBackend": {
    "type": "object",
    "properties": {
      "resource": {
        "ref": "io.k8s.api.core.v1.TypedLocalObjectReference",
        "description": "resource is an ObjectRef to another Kubernetes resource in the namespace of the Ingress object."
      },
      "service": {
        "ref": "io.k8s.api.networking.v1.IngressServiceBackend",
        "description": "service references a service as a backend."
      }
    }
  },
  "io.k8s.api.networking.v1.IngressClass": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "properties": {
          "annotations": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Annotations is an unstructured key value map stored with a resource that may be set by external tools to store and retrieve arbitrary metadata."
          },
          "finalizers": {
            "type": "array",
            "items": {
              "type": "string"
            },
            "description": "Must be empty before the object is deleted from the registry."
          },
          "generateName": {
            "type": "string",
            "description": "GenerateName is an optional prefix, used by the server, to generate a unique name ONLY IF the Name field has not been provided."
          },
          "labels": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Map of string keys and values that can be used to organize and categorize (scope and select) objects."
          },
          "name": {
            "type": "string",
            "description": "Name must be unique within a namespace."
          },
          "ownerReferences": {
            "type": "array",
            "items": {
              "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.OwnerReference"
            },
            "description": "List of objects depended by this object."
          }
        },
        "description": "metadata is the standard object metadata."
      },
      "spec": {
        "ref": "io.k8s.api.networking.v1.IngressClassSpec",
        "description": "spec is the desired state of the IngressClass."
      }
    }
  },
  "io.k8s.api.networking.v1.IngressClassParametersReference": {
    "type": "object",
    "properties": {
      "apiGroup": {
        "type": "string",
        "description": "apiGroup is the group for the resource being referenced."
      },
      "kind": {
        "type": "string",
        "description": "kind is the type of resource being referenced."
      },
      "name": {
        "type": "string",
        "description": "name is the name of resource being referenced."
      },
      "namespace": {
        "type": "string",
        "description": "namespace is the namespace of the resource being referenced."
      },
      "scope": {
        "type": "string",
        "description": "scope represents if this refers to a cluster or namespace scoped resource."
      }
    },
    "required": [
      "kind",
      "name"
    ]
  },
  "io.k8s.api.networking.v1.IngressClassSpec": {
    "type": "object",
    "properties": {
      "controller": {
        "type": "string",
        "description": "controller refers to the name of the controller that should handle this class."
      },
      "parameters": {
        "ref": "io.k8s.api.networking.v1.IngressClassParametersReference",
        "description": "parameters is a link to a custom resource containing additional configuration for the controller."
      }
    }
  },
  "io.k8s.api.networking.v1.IngressRule": {
    "type": "object",
    "properties": {
      "host": {
        "type": "string",
        "description": "host is the fully qualified domain name of a network host, as defined by RFC 3986."
      },
      "http": {
        "ref": "io.k8s.api.networking.v1.HTTPIngressRuleValue",
        "description": "http is a HTTP IngressRuleValue, which contains a list of http selectors"
      }
    }
  },
  "io.k8s.api.networking.v1.IngressServiceBackend": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "name is the referenced service."
      },
      "port": {
        "ref": "io.k8s.api.networking.v1.ServiceBackendPort",
        "description": "port of the referenced service."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.networking.v1.IngressSpec": {
    "type": "object",
    "properties": {
      "defaultBackend": {
        "ref": "io.k8s.api.networking.v1.IngressBackend",
        "description": "defaultBackend is the backend that should handle requests that don't match any rule."
      },
      "ingressClassName": {
        "type": "string",
        "description": "ingressClassName is the name of an IngressClass cluster resource."
      },
      "rules": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.IngressRule"
        },
        "description": "rules is a list of host rules used to configure the Ingress."
      },
      "tls": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.IngressTLS"
        },
        "description": "tls represents the TLS configuration."
      }
    }
  },
  "io.k8s.api.networking.v1.IngressTLS": {
    "type": "object",
    "properties": {
      "hosts": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "hosts is a list of hosts included in the TLS certificate."
      },
      "secretName": {
        "type": "string",
        "description": "secretName is the name of the secret used to terminate TLS traffic on port 443."
      }
    }
  },
  "io.k8s.api.networking.v1.NetworkPolicy": {
    "type": "object",
    "properties": {
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "description": "metadata is the standard object metadata."
      },
      "spec": {
        "ref": "io.k8s.api.networking.v1.NetworkPolicySpec",
        "description": "spec represents the specification of the desired behavior for this NetworkPolicy."
      }
    }
  },
  "io.k8s.api.networking.v1.NetworkPolicyEgressRule": {
    "type": "object",
    "properties": {
      "ports": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.NetworkPolicyPort"
        },
        "description": "ports is a list of destination ports for outgoing traffic."
      },
      "to": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.NetworkPolicyPeer"
        },
        "description": "to is a list of destinations for outgoing traffic of pods selected for this rule."
      }
    }
  },
  "io.k8s.api.networking.v1.NetworkPolicyIngressRule": {
    "type": "object",
    "properties": {
      "from": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.NetworkPolicyPeer"
        },
        "description": "from is a list of sources which should be able to access the pods selected for this rule."
      },
      "ports": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.NetworkPolicyPort"
        },
        "description": "ports is a list of ports which should be made accessible on the pods selected for this rule."
      }
    }
  },
  "io.k8s.api.networking.v1.NetworkPolicyPeer": {
    "type": "object",
    "properties": {
      "ipBlock": {
        "ref": "io.k8s.api.networking.v1.IPBlock",
        "description": "ipBlock defines policy on a particular IPBlock."
      },
      "namespaceSelector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "namespaceSelector selects namespaces using cluster-scoped labels."
      },
      "podSelector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "podSelector is a label selector which selects pods."
      }
    }
  },
  "io.k8s.api.networking.v1.NetworkPolicyPort": {
    "type": "object",
    "properties": {
      "endPort": {
        "type": "integer",
        "format": "int32",
        "description": "endPort indicates that the range of ports from port to endPort if set, inclusive, should be allowed by the policy."
      },
      "port": {
        "ref": "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
        "description": "port represents the port on the given protocol."
      },
      "protocol": {
        "type": "string",
        "enum": [
          "SCTP",
          "TCP",
          "UDP"
        ],
        "description": "protocol represents the protocol (TCP, UDP, or SCTP) which traffic must match."
      }
    }
  },
  "io.k8s.api.networking.v1.NetworkPolicySpec": {
    "type": "object",
    "properties": {
      "egress": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.NetworkPolicyEgressRule"
        },
        "description": "egress is a list of egress rules to be applied to the selected pods."
      },
      "ingress": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.networking.v1.NetworkPolicyIngressRule"
        },
        "description": "ingress is a list of ingress rules to be applied to the selected pods."
      },
      "podSelector": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector",
        "description": "podSelector selects the pods to which this NetworkPolicy object applies."
      },
      "policyTypes": {
        "type": "array",
        "items": {
          "type": "string",
          "enum": [
            "Egress",
            "Ingress"
          ]
        },
        "description": "policyTypes is a list of rule types that the NetworkPolicy relates to."
      }
    }
  },
  "io.k8s.api.networking.v1.ServiceBackendPort": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "name is the name of the port on the Service."
      },
      "number": {
        "type": "integer",
        "format": "int32",
        "description": "number is the numerical port number (e.g. 80) on the Service."
      }
    }
  },
  "io.k8s.api.scheduling.v1alpha3.TopologyConstraint": {
    "type": "object",
    "properties": {
      "key": {
        "type": "string",
        "description": "key specifies the key of the node label representing the topology domain."
      }
    },
    "required": [
      "key"
    ]
  },
  "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupAllDisruptionMode": {
    "type": "object"
  },
  "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupBasicSchedulingPolicy": {
    "type": "object"
  },
  "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupDisruptionMode": {
    "type": "object",
    "properties": {
      "all": {
        "ref": "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupAllDisruptionMode",
        "description": "all specifies that all pods in the group must be disrupted together."
      },
      "single": {
        "ref": "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupSingleDisruptionMode",
        "description": "single specifies that pods can be disrupted independently from each other."
      }
    }
  },
  "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupGangSchedulingPolicy": {
    "type": "object",
    "properties": {
      "minCount": {
        "type": "integer",
        "format": "int32",
        "description": "minCount is the minimum number of pods that must be scheduled at the same time for the scheduler to admit the entire group."
      }
    }
  },
  "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupResourceClaim": {
    "type": "object",
    "properties": {
      "name": {
        "type": "string",
        "description": "name uniquely identifies this resource claim inside the group."
      },
      "resourceClaimName": {
        "type": "string",
        "description": "resourceClaimName is the name of a ResourceClaim object in the same namespace."
      },
      "resourceClaimTemplateName": {
        "type": "string",
        "description": "resourceClaimTemplateName is the name of a ResourceClaimTemplate object in the same namespace."
      }
    },
    "required": [
      "name"
    ]
  },
  "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupSchedulingConstraints": {
    "type": "object",
    "properties": {
      "topology": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.scheduling.v1alpha3.TopologyConstraint"
        },
        "description": "topology specifies desired topological placements for all pods within the pod group."
      }
    }
  },
  "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupSchedulingPolicy": {
    "type": "object",
    "properties": {
      "basic": {
        "ref": "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupBasicSchedulingPolicy",
        "description": "basic specifies that standard, pod-by-pod Kubernetes scheduling behavior should be used."
      },
      "gang": {
        "ref": "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupGangSchedulingPolicy",
        "description": "gang specifies all-or-nothing scheduling semantics."
      }
    }
  },
  "io.k8s.api.scheduling.v1alpha3.WorkloadPodGroupSingleDisruptionMode": {
    "type": "object"
  },
  "io.k8s.api.storage.v1.StorageClass": {
    "type": "object",
    "properties": {
      "allowVolumeExpansion": {
        "type": "boolean",
        "description": "allowVolumeExpansion shows whether the storage class allow volume expand."
      },
      "allowedTopologies": {
        "type": "array",
        "items": {
          "ref": "io.k8s.api.core.v1.TopologySelectorTerm"
        },
        "description": "allowedTopologies restrict the node topologies where volumes can be dynamically provisioned."
      },
      "metadata": {
        "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
        "properties": {
          "annotations": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Annotations is an unstructured key value map stored with a resource that may be set by external tools to store and retrieve arbitrary metadata."
          },
          "finalizers": {
            "type": "array",
            "items": {
              "type": "string"
            },
            "description": "Must be empty before the object is deleted from the registry."
          },
          "generateName": {
            "type": "string",
            "description": "GenerateName is an optional prefix, used by the server, to generate a unique name ONLY IF the Name field has not been provided."
          },
          "labels": {
            "type": "object",
            "additionalProperties": {
              "type": "string"
            },
            "description": "Map of string keys and values that can be used to organize and categorize (scope and select) objects."
          },
          "name": {
            "type": "string",
            "description": "Name must be unique within a namespace."
          },
          "ownerReferences": {
            "type": "array",
            "items": {
              "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.OwnerReference"
            },
            "description": "List of objects depended by this object."
          }
        },
        "description": "metadata is the standard object metadata."
      },
      "mountOptions": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "mountOptions controls the mountOptions for dynamically provisioned PersistentVolumes of this storage class."
      },
      "parameters": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "parameters holds the parameters for the provisioner that should create volumes of this storage class."
      },
      "provisioner": {
        "type": "string",
        "description": "provisioner indicates the type of the provisioner."
      },
      "reclaimPolicy": {
        "type": "string",
        "enum": [
          "Delete",
          "Recycle",
          "Retain"
        ],
        "description": "reclaimPolicy controls the reclaimPolicy for dynamically provisioned PersistentVolumes of this storage class."
      },
      "volumeBindingMode": {
        "type": "string",
        "enum": [
          "Immediate",
          "WaitForFirstConsumer"
        ],
        "description": "volumeBindingMode indicates how PersistentVolumeClaims should be provisioned and bound."
      }
    },
    "required": [
      "provisioner"
    ]
  },
  "io.k8s.apimachinery.pkg.api.resource.Quantity": {
    "oneOf": [
      {
        "type": "string"
      },
      {
        "type": "number"
      }
    ],
    "format": "quantity",
    "description": "Quantity is a fixed-point representation of a number."
  },
  "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector": {
    "type": "object",
    "properties": {
      "matchExpressions": {
        "type": "array",
        "items": {
          "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelectorRequirement"
        },
        "description": "matchExpressions is a list of label selector requirements."
      },
      "matchLabels": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "matchLabels is a map of {key,value} pairs."
      }
    }
  },
  "io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelectorRequirement": {
    "type": "object",
    "properties": {
      "key": {
        "type": "string",
        "description": "key is the label key that the selector applies to."
      },
      "operator": {
        "type": "string",
        "description": "operator represents a key's relationship to a set of values."
      },
      "values": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "values is an array of string values."
      }
    },
    "required": [
      "key",
      "operator"
    ]
  },
  "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta": {
    "type": "object",
    "properties": {
      "annotations": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "Annotations is an unstructured key value map stored with a resource that may be set by external tools to store and retrieve arbitrary metadata."
      },
      "finalizers": {
        "type": "array",
        "items": {
          "type": "string"
        },
        "description": "Must be empty before the object is deleted from the registry."
      },
      "generateName": {
        "type": "string",
        "description": "GenerateName is an optional prefix, used by the server, to generate a unique name ONLY IF the Name field has not been provided."
      },
      "labels": {
        "type": "object",
        "additionalProperties": {
          "type": "string"
        },
        "description": "Map of string keys and values that can be used to organize and categorize (scope and select) objects."
      },
      "name": {
        "type": "string",
        "description": "Name must be unique within a namespace."
      },
      "namespace": {
        "type": "string",
        "description": "Namespace defines the space within which each name must be unique."
      },
      "ownerReferences": {
        "type": "array",
        "items": {
          "ref": "io.k8s.apimachinery.pkg.apis.meta.v1.OwnerReference"
        },
        "description": "List of objects depended by this object."
      }
    }
  },
  "io.k8s.apimachinery.pkg.apis.meta.v1.OwnerReference": {
    "type": "object",
    "properties": {
      "apiVersion": {
        "type": "string",
        "description": "API version of the referent."
      },
      "blockOwnerDeletion": {
        "type": "boolean",
        "description": "If true, AND if the owner has the \"foregroundDeletion\" finalizer, then the owner cannot be deleted from the key-value store until this reference is removed."
      },
      "controller": {
        "type": "boolean",
        "description": "If true, this reference points to the managing controller."
      },
      "kind": {
        "type": "string",
        "description": "Kind of the referent."
      },
      "name": {
        "type": "string",
        "description": "Name of the referent."
      },
      "uid": {
        "type": "string",
        "description": "UID of the referent."
      }
    },
    "required": [
      "apiVersion",
      "kind",
      "name",
      "uid"
    ]
  },
  "io.k8s.apimachinery.pkg.util.intstr.IntOrString": {
    "format": "int-or-string",
    "oneOf": [
      {
        "type": "integer"
      },
      {
        "type": "string"
      }
    ],
    "intOrString": true,
    "description": "IntOrString is a type that can hold an int32 or a string."
  }
}

Object.defineProperty(schemas, Symbol.for('kubeatlas.openapi.source'), { value: schemaSource })
