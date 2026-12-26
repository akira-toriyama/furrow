package fsstore

import (
	"path/filepath"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The paths of a store's files, for a test that reads or plants one behind
// the store's back. The store itself has only their names under its
// directory (taskRel, bodyRel, shardRel): it reaches no file by path.

func (s *Store) tasksDir() string          { return filepath.Join(s.root, core.TaskShards.Dir) }
func (s *Store) taskPath(id string) string { return filepath.Join(s.tasksDir(), id+".json") }
func (s *Store) epicPath(id string) string {
	return filepath.Join(s.root, core.EpicShards.Dir, id+".json")
}
func (s *Store) bodiesDir() string { return filepath.Join(s.root, bodiesDir) }
func (s *Store) assetsDir() string { return filepath.Join(s.bodiesDir(), "assets") }
