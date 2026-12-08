#ifndef ENABLED_H
#define ENABLED_H

int mount_filesystem(fs_state_t *state, const char *mount, int debug);
int invalidate_inode(fs_state_t *state, ino_t ino);
int delete_entry(fs_state_t *state, ino_t parent, ino_t ino, const char *name);

#endif
