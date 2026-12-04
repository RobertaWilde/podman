####> This option file is used in:
####>   podman pod clone, pod create, podman-pod.unit.5.md.in
####> If file is edited, make sure the changes
####> are applicable to all of those.
<< if is_quadlet >>
### `UIDMap=container_uid:from_uid[:amount]`
<< else >>
#### **--uidmap**=*container_uid:from_uid[:amount]*
<< endif >>

Run all containers in the pod in a new user namespace using the supplied mapping. This
option conflicts with the << '**UserNS=**' if is_quadlet else '**--userns**' >> and << '**SubUIDMap=**' if is_quadlet else '**--subuidname**' >> options. This
option provides a way to map host UIDs to container UIDs. It can be passed
several times to map different ranges.

Container and host ID ranges must not overlap, all IDs must fit in the 32-bit
Linux ID space, and rootful mappings must not cover host UID or GID 0. Gaps
between individual ranges are allowed. See **--uidmap** in **podman-create(1)**
for details on rootful and rootless mappings.
