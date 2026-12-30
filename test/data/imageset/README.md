# Image set exports

`mediux-show-set-41471.yaml` and `mediux-movie-set-28860.yaml` are MediUX's
YAML exports of a show set and a movie set, as
`https://api.mediux.io/show-set/41471.yaml` and
`https://api.mediux.io/movie-set/28860.yaml` answered on 2026-12-30, unchanged:
the shape `pkg/imageset` reads since MediUX's move to mediux.io
(docs.mediux.io/api/guides/yaml-export). Neither set has a logo; the tests add
a `url_logo` line to the show's.
