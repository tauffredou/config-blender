<script setup lang="ts">
import { computed, ref, watch } from "vue"
import { toast } from "vue-sonner"
import { ArrowDown, ArrowUp, Plus, Trash2 } from "@lucide/vue"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Card, CardContent } from "@/components/ui/card"
import { Textarea } from "@/components/ui/textarea"
import { api } from "@/lib/api"
import { notifyError } from "@/lib/notify"
import type { LayerSpec, RecipeSpec, SourceConfig } from "@/lib/types"
import { useAuth } from "@/composables/useAuth"

const props = defineProps<{
  name: string
  spec: RecipeSpec
}>()

const emit = defineEmits<{
  saved: []
}>()

const { hasRole } = useAuth()
const canWrite = computed(() => hasRole("admin", "contributor"))
const mode = ref<"builder" | "json">("builder")
const specDraft = ref<RecipeSpec>(cloneSpec(props.spec))
const jsonText = ref(JSON.stringify(specDraft.value, null, 2))
const saving = ref(false)

// Registered Git sources (docs/07-open-questions.md): the builder only
// ever lets a layer *select* one by name — never type a raw repo URL, so
// credentials embedded in a URL can never pass through this form.
const sources = ref<SourceConfig[]>([])
async function loadSources() {
  try {
    sources.value = (await api.listSources()).sources
  } catch (e) {
    notifyError("Failed to load Git sources", e)
  }
}
loadSources()

function cloneSpec(spec: RecipeSpec): RecipeSpec {
  // JSON round-trip rather than structuredClone: spec is a reactive Vue
  // prop (a Proxy), which structuredClone refuses to clone.
  return JSON.parse(JSON.stringify({ ...spec, layers: spec.layers ?? [] }))
}

watch(
  () => props.spec,
  (spec) => {
    specDraft.value = cloneSpec(spec)
    jsonText.value = JSON.stringify(specDraft.value, null, 2)
  },
)

function switchMode(next: "builder" | "json") {
  if (next === mode.value) return
  if (next === "json") {
    jsonText.value = JSON.stringify(specDraft.value, null, 2)
  } else {
    try {
      specDraft.value = cloneSpec(JSON.parse(jsonText.value))
    } catch (e) {
      notifyError("Invalid JSON", e)
      return
    }
  }
  mode.value = next
}

function addLayer() {
  const layer: LayerSpec = {
    name: `layer-${specDraft.value.layers.length + 1}`,
    type: "static",
    source: { sourceRef: sources.value[0]?.name ?? "", path: "", ref: "" },
  }
  specDraft.value.layers.push(layer)
}

function removeLayer(index: number) {
  specDraft.value.layers.splice(index, 1)
}

function moveLayer(index: number, direction: -1 | 1) {
  const target = index + direction
  if (target < 0 || target >= specDraft.value.layers.length) return
  const layers = specDraft.value.layers
  ;[layers[index], layers[target]] = [layers[target], layers[index]]
}

async function save() {
  let spec: RecipeSpec
  if (mode.value === "json") {
    try {
      spec = JSON.parse(jsonText.value)
    } catch (e) {
      notifyError("Invalid JSON", e)
      return
    }
  } else {
    spec = specDraft.value
  }
  if (!canWrite.value) {
    toast.error("Access denied", { description: "Requires the admin or contributor role." })
    return
  }

  saving.value = true
  try {
    await api.putRecipe(props.name, spec)
    toast.success(`New version of "${props.name}" saved.`)
    emit("saved")
  } catch (e) {
    notifyError("Save failed", e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="space-y-3">
    <div class="flex gap-1">
      <Button :variant="mode === 'builder' ? 'secondary' : 'ghost'" size="sm" @click="switchMode('builder')">
        Builder
      </Button>
      <Button :variant="mode === 'json' ? 'secondary' : 'ghost'" size="sm" @click="switchMode('json')">
        Advanced JSON
      </Button>
    </div>

    <div v-if="mode === 'builder'" class="space-y-3">
      <p class="text-xs text-muted-foreground">
        Layers are applied in order — each layer merges on top of the ones before it.
      </p>

      <Card v-for="(layer, i) in specDraft.layers" :key="i" class="py-3">
        <CardContent class="space-y-2.5 px-3">
          <div class="flex items-start justify-between gap-2">
            <div class="grid flex-1 grid-cols-2 gap-2">
              <div class="space-y-1">
                <Label class="text-xs text-muted-foreground">Name</Label>
                <Input v-model="layer.name" placeholder="base" class="h-7 text-xs" />
              </div>
              <div class="space-y-1">
                <Label class="text-xs text-muted-foreground">Type</Label>
                <select
                  v-model="layer.type"
                  class="dark:bg-input/30 border-input focus-visible:border-ring focus-visible:ring-ring/50 h-7 w-full rounded-lg border bg-transparent px-2 text-xs outline-none focus-visible:ring-3"
                >
                  <option value="static">Static (YAML/JSON)</option>
                  <option value="dynamic">Dynamic (Starlark)</option>
                </select>
              </div>
            </div>
            <div class="flex gap-0.5 pt-5">
              <Button variant="ghost" size="icon" class="size-7" :disabled="i === 0" @click="moveLayer(i, -1)">
                <ArrowUp class="size-3.5" />
              </Button>
              <Button
                variant="ghost"
                size="icon"
                class="size-7"
                :disabled="i === specDraft.layers.length - 1"
                @click="moveLayer(i, 1)"
              >
                <ArrowDown class="size-3.5" />
              </Button>
              <Button variant="ghost" size="icon" class="size-7 text-destructive" @click="removeLayer(i)">
                <Trash2 class="size-3.5" />
              </Button>
            </div>
          </div>

          <div class="grid grid-cols-3 gap-2">
            <div class="space-y-1">
              <Label class="text-xs text-muted-foreground">Git source</Label>
              <select
                v-model="layer.source.sourceRef"
                class="dark:bg-input/30 border-input focus-visible:border-ring focus-visible:ring-ring/50 h-7 w-full rounded-lg border bg-transparent px-2 text-xs outline-none focus-visible:ring-3"
              >
                <option value="" disabled>Choose a source…</option>
                <option v-for="src in sources" :key="src.name" :value="src.name">{{ src.name }}</option>
              </select>
            </div>
            <div class="space-y-1">
              <Label class="text-xs text-muted-foreground">Path</Label>
              <Input
                v-model="layer.source.path"
                :placeholder="layer.type === 'dynamic' ? 'compute.star' : 'base.yaml'"
                class="h-7 text-xs"
              />
            </div>
            <div class="space-y-1">
              <Label class="text-xs text-muted-foreground">Ref</Label>
              <Input v-model="layer.source.ref" placeholder="main" class="h-7 text-xs" />
            </div>
          </div>
        </CardContent>
      </Card>

      <Button variant="secondary" size="sm" @click="addLayer">
        <Plus class="size-3.5" />
        Add layer
      </Button>

      <p v-if="sources.length === 0" class="text-xs text-muted-foreground">
        No Git sources registered — add one from "⚙ Git sources" in the sidebar
        before you can pick a repository here.
      </p>
      <p v-if="specDraft.layers.length > 1" class="text-xs text-muted-foreground">
        `mergePolicy` (list merge strategy) can still be edited in Advanced JSON.
      </p>
    </div>

    <Textarea v-else v-model="jsonText" spellcheck="false" class="h-[26rem] font-mono text-xs" />

    <Button :disabled="!canWrite || saving" @click="save">
      {{ saving ? "Saving…" : "Save (new version)" }}
    </Button>
  </div>
</template>
