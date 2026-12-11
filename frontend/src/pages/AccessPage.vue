<script lang="ts" setup>
import { DeleteProjects } from "../../wailsjs/go/main/ProjectHandler";
import { reactive, ref, onMounted, computed, watch } from "vue";
import {
  OpenFuse,
  UpdateFuse,
  ChangeMountPoint,
  FilesOpen,
  InitFuse,
} from "../../wailsjs/go/main/App";
import type {
  CDataTableHeader,
  CDataTableData,
  CPaginationOptions,
} from "@cscfi/csc-ui";
import { CAlertType } from "@cscfi/csc-ui";
import { EventsEmit, EventsOn } from "../../wailsjs/runtime";
import { TabType } from "../types/common";

const props = defineProps<{
  defaultMountpoint: string,
}>();

const projectHeaders: CDataTableHeader[] = [
  { key: "name", value: "Name" },
  { key: "repository", value: "Location" },
  {
    key: "progress",
    value: "Progress",
    width: "200px",
    sortable: false,
    component: {
      tag: "c-progress-bar",
      injectValue: true,
      params: {
        style: { width: "100%" },
        singleLine: true,
      },
    },
  },
];

const projectData = reactive<CDataTableData[]>([]);

const pageIdx = ref(1);
const projectKey = ref(0);
const updating = ref(false);
const mountpoint = ref("");
const loading = ref(false);
const virusFound = ref(false);

const allContainers = ref(0);
const loadedContainers = ref(0);
const globalProgress = computed(() =>
  (allContainers.value <= 0 ? 0 : Math.floor(loadedContainers.value / allContainers.value * 100))
);

const paginationOptions: CPaginationOptions = {
  itemCount: projectData.length,
  itemsPerPage: 5,
  currentPage: 1,
  startFrom: 0,
  endTo: 4,
};

onMounted(() => {
  DeleteProjects(); // so that reloading in development mode does not duplicate data
});

EventsOn("showProgress", () => {
  pageIdx.value = 2;
  loading.value = false;
  allContainers.value *= -1;
});

EventsOn("updateGlobalProgress", (nom: number, denom: number) => {
  loadedContainers.value += nom;
  allContainers.value += denom;
});

EventsOn("updateProjectProgress", (name: string, repository: string, progress: number) => {
  let idx: number = projectData.findIndex((row) => row["name"].value === name && row["repository"].value === repository);
  if (idx == -1) {
    let item: CDataTableData = {name: {value: name}, repository: {value: repository}};
    item["repository"].formattedValue = repository.replace("-", " ");
    item["progress"] = {"value": 0};
    projectData.push(item);
  } else if (progress > (projectData[idx]["progress"].value as number)) {
    projectData[idx]["progress"].value = progress;
  }
  projectKey.value++;
});

EventsOn("fuseReady", () => {pageIdx.value = 4; updating.value = false;});

// Signals received during an update are ignored, as in the CLI
EventsOn("update", () => {
  if (!updating.value) {
    update();
  }
});

EventsOn("virusFound", () => {virusFound.value = true;});

watch(() => props.defaultMountpoint, (newVal: string) => {
  if (newVal) {
    mountpoint.value = newVal;
  }
});

function changeMountPoint() {
  ChangeMountPoint().then((dir: string) => {
    mountpoint.value = dir;
  }).catch((e) => {
    EventsEmit("showToast", "Could not change folder", e);
  });
}

function update() {
  updating.value = true;

  FilesOpen().then((open: boolean) => {
    if (open) {
      updating.value = false;
    } else {
      virusFound.value = false;
      allContainers.value = 0;
      loadedContainers.value = 0;

      projectData.forEach((project) => {
        project["progress"].value = 0;
      });
      projectKey.value = 0;

      UpdateFuse();
    }
  });
}
</script>

<template>
  <div class="container">
    <c-steps :value="pageIdx">
      <c-step>Choose folder</c-step>
      <c-step>Prepare access</c-step>
      <c-step>Access ready</c-step>
    </c-steps>

    <div v-if="pageIdx == 1">
      <h2>Choose a folder for accessible files</h2>
      <p>
        By clicking <b>Continue</b>, Data Gateway creates a <b>Projects</b> folder by default, where files are accessible in read-only mode.

        If the field below is empty, choose an empty folder (no files inside) by clicking <b>Change</b>.
      </p>
      <c-row gap="20">
        <c-text-field :value="mountpoint" hide-details readonly />
        <c-button outlined @click="changeMountPoint">
          Change
        </c-button>
      </c-row>
      <c-button
        class="continue-button"
        :loading="loading"
        :disabled="!mountpoint"
        @click="if (!loading) InitFuse(); loading = true;"
      >
        Continue
      </c-button>
    </div>
    <div v-else>
      <h2>{{ pageIdx == 2 ? "Preparing access" : "Access ready" }}</h2>
      <div v-if="pageIdx > 2">
        <ul>
          <li><b>Open folder</b>: View your project content by clicking <b>Open folder</b>.</li>
          <li><b>Update access</b>: After making changes to your project content, close the Projects folder and click <b>Update access</b>.</li>
          <li><b>Disconnect and sign out</b>: Before closing Data Gateway connection, close the <b>Projects</b> folder and then click <b>Disconnect and sign out</b>.</li>
        </ul>
        <c-row gap="20" justify="end">
          <c-button outlined :disabled="updating" @click="update">
            Update access
          </c-button>
          <c-button :disabled="updating" @click="OpenFuse">
            Open folder
          </c-button>
        </c-row>
      </div>
      <c-alert v-if="virusFound" :type="CAlertType.Warning">
        <div slot="title">
          Potential threat detected
        </div>

        <span>
          Check
          <c-link underline @click="EventsEmit('changeTab', 'Logs' as TabType);">Logs</c-link>
          for details.
          You can preview the suspicious file now, but before proceeding:
        </span>
        <ul>
          <li>
            <strong>If you imported the files:</strong> Scan the suspicious files
            on your laptop with an antivirus software. If the result is positive,
            re-upload a clean version via SD Connect.
          </li>
          <li>
            <strong>If the files are from a public register or Findata authority:</strong>
            contact the source with the logs
          </li>
        </ul>
        No automatic actions will be taken.
      </c-alert>
      <p class="smaller-text">
        {{ pageIdx == 2 ?
          "Please wait, this might take a few minutes." :
          "Data Gateway is ready to be used." }}
      </p>
      <c-progress-bar label="complete" :value="globalProgress" />
      <c-data-table
        :key="projectKey"
        class="gateway-table"
        :data.prop="projectData"
        :headers.prop="projectHeaders"
        :pagination="paginationOptions"
        :hide-footer="projectData.length <= 5"
      />
    </div>
  </div>
</template>

<style scoped>
c-text-field {
  width: 500px;
}

c-alert {
  margin-top: 20px;
  display: block;
}

li {
  margin-bottom: 10px;
}
</style>
