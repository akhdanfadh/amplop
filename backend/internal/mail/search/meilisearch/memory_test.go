package meilisearch

import (
	"crypto/rand"
	"io"
	mathrand "math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/exec"
	tcmeilisearch "github.com/testcontainers/testcontainers-go/modules/meilisearch"

	"amplop/internal/mail/search"
	"amplop/internal/testkit/deployimage"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// The Meilisearch docker/compose.yaml runs, with the environment it gets
// there, does not keep more memory with each member it writes to, so all
// members' indexes fit a small server. The setting this rests on is
// experimental, so an update that changes or drops it shows here first:
// without it, the fourth member's writes end with over twice the memory of
// the first's.
func TestIndexingMemory(t *testing.T) {
	// Given a Meilisearch of the test's own, as other tests' writes count in
	// its memory too.
	environment, err := deployimage.Environment("meilisearch")
	require.NoError(t, err)
	image, err := deployimage.Ref("meilisearch")
	require.NoError(t, err)
	key := rand.Text()
	container, err := tcmeilisearch.Run(t.Context(), image,
		testcontainers.WithEnv(environment),
		// After the environment, whose key is not filled in.
		tcmeilisearch.WithMasterKey(key))
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)
	url, err := container.Address(t.Context())
	require.NoError(t, err)
	index := New(Settings{URL: url, Key: sensitive.NewText(key), IndexPrefix: "messages_"})
	require.NoError(t, index.Prepare(t.Context()))

	// When four members' messages are written.
	words := mathrand.New(mathrand.NewPCG(1, 2)) // the same words on every run
	var used []int
	for member := int64(1); member <= 4; member++ {
		documents := make([]search.Document, 40)
		for n := range documents {
			documents[n] = message("report")
			documents[n].BodyText = manyWords(words, 50_000)
		}
		upsert(t, index, memberid.From(member), documents...)
		used = append(used, ownMemory(t, container))
	}

	// Then the last member's writes ended with about the memory the first's
	// did.
	// maxGrowth, in bytes, is far from both cases: on 1 to 16 cores the
	// memory grew by at most 13 MB with the setting, and by at least 121 MB
	// without it (v1.60.2, December 2026). The growth, not a ratio: with
	// few cores the first figure is small, and noise alone can nearly double it.
	const maxGrowth = 50_000_000
	assert.Less(t, used[3]-used[0], maxGrowth, "bytes after each member's writes: %v", used)
}

// manyWords returns text of at least size bytes, of 20,000 different words,
// so that Meilisearch has much to index in it.
func manyWords(random *mathrand.Rand, size int) string {
	var b strings.Builder
	for b.Len() < size {
		b.WriteString("w" + strconv.Itoa(random.IntN(20_000)) + " ")
	}
	return b.String()
}

// ownMemory returns the bytes of memory the processes of container hold
// themselves, without the files the system keeps in memory for them
// (https://docs.kernel.org/admin-guide/cgroup-v2.html, "memory.stat").
func ownMemory(t *testing.T, container testcontainers.Container) int {
	t.Helper()
	_, output, err := container.Exec(t.Context(), []string{"cat", "/sys/fs/cgroup/memory.stat"}, exec.Multiplexed())
	require.NoError(t, err)
	stat, err := io.ReadAll(output)
	require.NoError(t, err)
	for line := range strings.Lines(string(stat)) {
		if number, ok := strings.CutPrefix(line, "anon "); ok {
			bytes, err := strconv.Atoi(strings.TrimSpace(number))
			require.NoError(t, err)
			return bytes
		}
	}
	require.FailNow(t, "memory.stat has no anon line")
	return 0
}
