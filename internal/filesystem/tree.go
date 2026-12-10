package filesystem

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	"sda-filesystem/internal/api"
	"sda-filesystem/internal/logs"
)

const numRoutines = 4
const segmentsSuffix = "_segments"

// bucketInfo is a packet of information sent through a channel to createObjects()
type bucketInfo struct {
	path       string
	bucketNode *goNode
	segmented  bool
}

// buildGoTree gets the metadata from S3 and builds a tree in Go to represent the filesystem structure.
// Existing Go nodes are reused. No C memory is allocated, so this can be called before the filesystem is mounted.
func buildGoTree() {
	oldRoot := fi.root
	fi.root = newGoNode(api.Metadata{Name: "", Size: 0, LastModified: nil}, true)
	fi.root.cNode = rootCNode()
	if oldRoot != nil {
		fi.root.children = oldRoot.children
	}

	numJobs := 0
	bucketNodes := make(map[string]map[string]*goNode)
	repositories := api.GetRepositories()

	for _, rep := range repositories {
		logs.Infof("Beginning filling in %s", rep)

		// Create folder for repository (SD Connect/SD Apply)
		meta := api.Metadata{Name: rep.ForPath(), Size: 0, LastModified: nil}
		makeNode(fi.root.children, meta, true, false, "")

		// Get buckets for repository
		buckets, err := api.GetBuckets(rep)
		if err != nil {
			logs.Error(err)
			keepContents(fi.root.children[rep.ForPath()], rep.ForPath(), err)

			continue
		}

		buckets, segmentBuckets := separateSegmentBuckets(buckets)
		numJobs += len(buckets)

		parentChildren := fi.root.children[rep.ForPath()].children
		parentPath := rep.ForPath()

		// Create project directory for SD Connect
		if rep == api.SDConnect {
			project := api.GetProjectName()
			projectPath := parentPath + "/" + project
			logs.Debugf("Creating directory %s", filepath.FromSlash(projectPath))
			meta := api.Metadata{Name: project, Size: 0, LastModified: nil}
			makeNode(parentChildren, meta, true, false, parentPath)

			parentChildren = parentChildren[project].children
			parentPath = projectPath

			if fi.guiFun != nil {
				fi.guiFun(rep, project, len(buckets))
			}
		}

		bucketNodes[parentPath] = make(map[string]*goNode, len(buckets))

		// Create bucket directories
		for i := range buckets {
			bucketPath := parentPath + "/" + buckets[i].Name
			logs.Debugf("Creating directory %s", filepath.FromSlash(bucketPath))
			bucketSafe := makeNode(parentChildren, buckets[i], true, true, parentPath)

			bucketNodes[parentPath][bucketSafe] = parentChildren[bucketSafe]

			if rep != api.SDConnect && fi.guiFun != nil {
				fi.guiFun(rep, bucketSafe, 1)
			}
		}

		for i := range segmentBuckets {
			bucketName := strings.TrimSuffix(segmentBuckets[i].Name, segmentsSuffix)
			// S3 buckets assumed to not have any weird characters so the orignal name and
			// safe name should be the same
			// SD Apply datasets that represent buckets in this filesystem are assumed to
			// not be segmented
			if node, ok := parentChildren[bucketName]; ok {
				node.meta.Name = segmentBuckets[i].Name
			}
		}
	}

	if fi.guiFun != nil {
		fi.guiFun("", "", 0) // So that progressbar knows when to start to show progress
	}

	var wg sync.WaitGroup
	jobs := make(chan bucketInfo, numJobs)

	for w := 1; w <= numRoutines; w++ {
		wg.Go(func() {
			createObjects(jobs)
		})
	}

	for path := range bucketNodes {
		for nameSafe, node := range bucketNodes[path] {
			segmented := strings.HasSuffix(node.meta.Name, segmentsSuffix)
			node.meta.Name = strings.TrimSuffix(node.meta.Name, segmentsSuffix)
			jobs <- bucketInfo{"/" + path + "/" + nameSafe, node, segmented}
		}
	}
	close(jobs)

	wg.Wait()
}

func separateSegmentBuckets(buckets []api.Metadata) ([]api.Metadata, []api.Metadata) {
	lastIdx := len(buckets) - 1
	for i := 0; i <= lastIdx; i++ {
		if strings.HasSuffix(buckets[i].Name, segmentsSuffix) {
			for ; lastIdx > i; lastIdx-- {
				if !strings.HasSuffix(buckets[lastIdx].Name, segmentsSuffix) {
					break
				}
			}
			buckets[i], buckets[lastIdx] = buckets[lastIdx], buckets[i]
			lastIdx--
		}
	}

	return buckets[:lastIdx+1], buckets[lastIdx+1:]
}

var createObjects = func(jobs <-chan bucketInfo) {
	defer checkPanic()

	for j := range jobs {
		node := j.bucketNode
		path := j.path
		segmented := j.segmented

		nodesSafe := strings.Split(path, "/")
		repository := api.Repo(nodesSafe[1])

		logs.Debugf("Fetching data for %s", filepath.FromSlash(path))
		objects, err := api.GetObjects(repository, node.meta.Name, path, node.meta.Owner, "")
		if err != nil {
			logs.Error(err)
			keepContents(node, path, err)

			continue
		}
		segmentSizes := map[string]int64{}
		if segmented {
			segmentSizes, err = getObjectSizesFromSegments(repository, node.meta.Name)
			if err != nil {
				logs.Warningf("Object sizes may not be correct: %s", err.Error())
			}
		}

		meta := make([]api.Metadata, 0, len(objects))
		for i := range objects {
			// Prevent the creation of objects that are actually empty directories
			// Not sure if this is still a problem once we move to S3
			if strings.HasSuffix(objects[i].Name, "/") {
				continue
			}

			objects[i].Owner = node.meta.Owner
			if objects[i].Size == 0 {
				objects[i].Size = segmentSizes[objects[i].Name]
			}

			meta = append(meta, objects[i])
		}

		createLevel(node, meta, path)

		if fi.guiFun != nil {
			fi.guiFun(repository, nodesSafe[2], 1)
		}
	}
}

// keepContents is called when the contents of `node` could not be retrieved from storage during a filesystem update.
// Unless `err` indicates that the contents are no longer accessible, the contents from the previous update are kept
// so that a temporary error does not make files disappear from the filesystem.
func keepContents(node *goNode, path string, err error) {
	if len(node.children) == 0 || contentsInaccessible(err) {
		return
	}

	logs.Warningf("Showing previous contents of %s since they could not be updated", filepath.FromSlash(path))
	for _, child := range node.children {
		markPersistent(child)
	}
}

// contentsInaccessible checks `err` to see if it indicates that the data is definetly no longer
// accessible to the user
func contentsInaccessible(err error) bool {
	if errors.Is(err, api.ErrNoBuckets) || errors.Is(err, api.ErrInvalidBucketName) {
		return true
	}

	var se interface{ HTTPStatusCode() int }
	if !errors.As(err, &se) {
		return false
	}

	return se.HTTPStatusCode() == http.StatusForbidden || se.HTTPStatusCode() == http.StatusNotFound
}

// markPersistent marks `node` and all its descendants as still existing in storage
// so that they are not removed from the filesystem
func markPersistent(node *goNode) {
	node.rootPtr = fi.root
	for _, child := range node.children {
		markPersistent(child)
	}
}

// getObjectSizesFromSegments is used for getting the object sizes for buckets that
// have a matching segments bucket.
var getObjectSizesFromSegments = func(rep api.Repo, bucket string) (map[string]int64, error) {
	logs.Debugf("Fetching possible object sizes for bucket %s from matching segments bucket", bucket)
	objects, err := api.GetSegmentedObjects(rep, bucket+segmentsSuffix)
	if err != nil {
		return map[string]int64{}, fmt.Errorf("cannot fetch object sizes for bucket %s in %s: %w", bucket, rep, err)
	}

	objectSizes := make(map[string]int64)
	for i := range objects {
		pathNames := strings.Split(objects[i].Name, "/")
		actualObjectName := strings.Join(pathNames[:max(len(pathNames)-2, 0)], "/")
		objectSizes[actualObjectName] += objects[i].Size
	}

	return objectSizes, nil
}

// createLevel creates all the direct children of node `prnt` based on the metadata from `meta`
func createLevel(prnt *goNode, meta []api.Metadata, prntPath string) {
	childrenMeta := make(map[string][]api.Metadata)

	for i := range meta {
		parts := strings.SplitN(meta[i].Name, "/", 2)

		// If true, create the final object file
		if len(parts) == 1 {
			logs.Debugf("Creating file %s", filepath.FromSlash(prntPath+"/"+meta[i].Name))
			makeNode(prnt.children, meta[i], false, false, prntPath)

			continue
		}

		meta[i].Name = parts[1]
		childrenMeta[parts[0]] = append(childrenMeta[parts[0]], meta[i])
	}

	// Create all unique subdirectories at this level
	for key, value := range childrenMeta {
		md := api.Metadata{Name: key, Size: 0, LastModified: nil}
		logs.Debugf("Creating directory %s", filepath.FromSlash(prntPath+"/"+key))
		dirSafe := makeNode(prnt.children, md, true, false, prntPath)
		createLevel(prnt.children[dirSafe], value, prntPath+"/"+dirSafe)
	}
}

// makeNode adds a node into the Go tree structure. Returns node's name in filesystem.
func makeNode(siblings map[string]*goNode, meta api.Metadata, isDir, isBucket bool, pathSafe string) string {
	name := meta.Name
	if isBucket {
		// SD Apply datasets may be URLs; SD Connect buckets are never URLs, so no need to worry about them running through here
		if u, err := url.ParseRequestURI(meta.Name); err == nil {
			name = strings.TrimLeft(strings.TrimPrefix(name, u.Scheme), ":/")
		}
	}
	name = removeInvalidChars(name) // Redundant for SD Connect buckets and projects
	if !isDir {
		name = strings.TrimSuffix(name, ".c4gh")
	}

	// possibleMatch is either the node itself if the filesystem is currently being updated,
	// or it can be another node that just has the same safe name
	possibleMatch, ok := siblings[name]

	// Node already existed
	if reuseNode(possibleMatch, meta, isDir) {
		return name
	}

	// A folder or a file with the same safe name already exists
	newName, origName := "", meta.Name
	if ok {
		twin := possibleMatch
		// Create a unique suffix for file/folder and change name of node (whichever is possibly a file)
		// Do not change other node if it is from a previous iteration so that safe names stay the same across updates
		changeOtherNode := isDir && twin.children == nil && twin.cNode == nil
		changeDir := isDir && !changeOtherNode

		if changeOtherNode {
			origName = twin.meta.Name
		}
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(origName)))[0:6]

		if changeDir {
			newName = fmt.Sprintf("%s(%s)", name, sum)
		} else {
			parts := strings.SplitN(name, ".", 2)
			parts[0] = fmt.Sprintf("%s(%s)", parts[0], sum)
			newName = strings.Join(parts, ".")
		}

		if changeOtherNode {
			siblings[newName] = twin
		} else {
			name = newName
			// Node already existed under the unique name in a previous iteration
			if reuseNode(siblings[name], meta, isDir) {
				return name
			}
		}
	}

	if isDir && name != meta.Name {
		logs.Warningf("Directory %q under directory %s has had its name changed to %q", meta.Name, pathSafe, name)
	} else if (!isDir && name != strings.TrimSuffix(meta.Name, ".c4gh")) || newName != "" {
		if newName == "" {
			newName = name
		}
		logs.Warningf("File %q under directory %s has had its name changed to %q", origName, pathSafe, newName)
	}

	siblings[name] = newGoNode(meta, isDir)

	return name
}

// reuseNode checks whether `node` represents the same file/directory as `meta`.
// If it does, the node is updated with `meta` and marked as persistent.
func reuseNode(node *goNode, meta api.Metadata, isDir bool) bool {
	if node == nil || node.meta.Name != meta.Name || (node.children != nil) != isDir {
		return false
	}

	if !isDir && (node.meta.ETag != meta.ETag || node.meta.Size != meta.Size ||
		node.meta.LastModified.Unix() != meta.LastModified.Unix()) {
		node.modified = true
	}
	node.meta = meta
	node.rootPtr = fi.root

	return true
}

func newGoNode(meta api.Metadata, isDir bool) *goNode {
	node := goNode{meta: meta, rootPtr: fi.root}
	if isDir {
		node.children = make(map[string]*goNode)
	}

	return &node
}

var invalidCharReplacer = strings.NewReplacer(
	"/", "_", "#", "_", "%", "_", "$", "_", "+", "_",
	"|", "_", "@", "_", ":", "_", "&", "_", "!", "_",
	"?", "_", "<", "_", ">", "_", "'", "_", "\"", "_",
)

var removeInvalidChars = func(str string) string {
	// Remove characters which may interfere with filesystem structure
	return invalidCharReplacer.Replace(str)
}
