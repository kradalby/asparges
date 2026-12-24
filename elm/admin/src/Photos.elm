module Photos exposing
    ( Model
    , Msg(..)
    , Out(..)
    , Slot(..)
    , Upload
    , add
    , arriving
    , busySummary
    , dialog
    , get
    , image
    , init
    , isPending
    , liveRegion
    , photographerField
    , pick
    , remove
    , sizeNote
    , statusView
    , subscriptions
    , unsaved
    , update
    , uploadRow
    , uploadsFor
    )

{-| Everything about photos that the event editor and the gallery share:
uploading with progress, following the server while it prepares the sizes,
and the photographer credit with its small add-or-correct dialog.

A photo goes through: uploading (bytes) → checking (the server reads it) →
preparing (done of total sizes) → ready, or failed with a reason. Each state
is shown as words, so nothing depends on colour, and changes are announced
in a polite live region.

-}

import Api exposing (Photo, PhotoStatus, Photographer)
import Browser.Dom as Dom
import Dict exposing (Dict)
import File exposing (File)
import File.Select
import Html exposing (Html, div, img, label, option, p, span, text)
import Html.Attributes as A exposing (class)
import Html.Events exposing (onInput)
import Html.Keyed as Keyed
import Http
import Task
import Text
import Time
import Ui


type alias Model =
    { photos : Dict Int Photo
    , uploads : List Upload
    , next : Int
    , photographers : List Photographer
    , photographersFailed : Bool
    , dialog : Maybe Dialog
    , announce : String
    , polling : Bool

    -- Photos whose state came in since the status poll that is out was
    -- asked: for them its answer is the older one.
    , newer : List Int

    -- Bumped to rebuild the photographer selects, so a "new photographer"
    -- choice that was cancelled does not stay selected in the DOM.
    , selectKey : Int
    }


type alias Upload =
    { key : Int
    , slot : Slot
    , file : File
    , sent : Int
    , size : Int
    , state : UploadState
    }


{-| Where an upload goes: the event's main photo, its other photos, its
poster, or the gallery.
-}
type Slot
    = Main
    | Extra
    | Poster
    | Gallery


type UploadState
    = Sending
    | Checking
    | UploadFailed Api.Error


type alias Dialog =
    { forPhoto : Int
    , editing : Maybe Int
    , name : String
    , url : String
    , saving : Bool
    , error : Maybe Api.Error
    }


{-| What the page has to act on.
-}
type Out
    = Added Slot Photo
    | Credit Int (Maybe Int)


init : ( Model, Cmd Msg )
init =
    ( { photos = Dict.empty
      , uploads = []
      , next = 0
      , photographers = []
      , photographersFailed = False
      , dialog = Nothing
      , announce = ""
      , polling = False
      , newer = []
      , selectKey = 0
      }
    , Api.getPhotographers GotPhotographers
    )


{-| Remember photos the page shows, so their state is followed.
-}
add : List Photo -> Model -> Model
add photos model =
    { model
        | photos =
            -- An answer to an older request can arrive after a newer one.
            List.foldl
                (\p ->
                    Dict.update p.id
                        (\old ->
                            case old of
                                Just o ->
                                    if o.version > p.version then
                                        old

                                    else
                                        Just p

                                Nothing ->
                                    Just p
                        )
                )
                model.photos
                photos
        , newer = arrived (List.map .id photos) model
        , photographers =
            List.foldl
                (\p acc ->
                    case p.photographer of
                        Just ph ->
                            if List.any (\x -> x.id == ph.id) acc then
                                acc

                            else
                                acc ++ [ ph ]

                        Nothing ->
                            acc
                )
                model.photographers
                photos
    }


arrived : List Int -> Model -> List Int
arrived ids model =
    if model.polling then
        ids ++ model.newer

    else
        model.newer


{-| Forget a photo the page no longer shows, such as a deleted one, so its
state is no longer followed.
-}
remove : Int -> Model -> Model
remove id model =
    { model | photos = Dict.remove id model.photos }


get : Int -> Model -> Maybe Photo
get id model =
    Dict.get id model.photos


{-| Sizes are still to come. A ready photo without a preview has none to
come: an old one too thin for it.
-}
isPending : Photo -> Bool
isPending p =
    p.status.state == Api.Preparing


pendingIds : Model -> List Int
pendingIds model =
    Dict.values model.photos |> List.filter isPending |> List.map .id


uploadsFor : Slot -> Model -> List Upload
uploadsFor slot model =
    List.filter (\u -> u.slot == slot) model.uploads


{-| An upload for slot is on its way: what is in the slot now is about to
be replaced.
-}
arriving : Slot -> Model -> Bool
arriving slot =
    uploadsFor slot >> List.any (\u -> u.state == Sending || u.state == Checking)


{-| What leaving the page would lose: uploads on their way, or stopped by a
lost connection and kept to send again (one the server refused has nothing
left to lose), and a photographer typed into the dialog but not saved.
-}
unsaved : Model -> Bool
unsaved model =
    List.any
        (\u ->
            case u.state of
                UploadFailed (Api.Problems _) ->
                    False

                _ ->
                    True
        )
        model.uploads
        || (case model.dialog of
                Just d ->
                    ( d.name, d.url )
                        /= (List.filter (\p -> Just p.id == d.editing) model.photographers
                                |> List.head
                                |> Maybe.map (\p -> ( p.name, p.url ))
                                |> Maybe.withDefault ( "", "" )
                           )

                Nothing ->
                    False
           )


{-| The server's limit (images.MaxUpload). A bigger file is refused before
it is sent: the server answers before reading it, which a browser often
reports as a lost connection, inviting her to send it again.
-}
maxUpload : Int
maxUpload =
    40 * 1024 * 1024



-- UPDATE


type Msg
    = Pick Slot Bool
    | Picked Slot File (List File)
    | Progress Int Http.Progress
    | Uploaded Int (Result Api.Error Photo)
    | Cancel Int
    | Retry Int
    | Dismiss Int
    | Poll
    | GotStatuses (List Int) (Result Api.Error (Dict Int PhotoStatus))
    | Prepare Int
    | Prepared Int (Result Api.Error PhotoStatus)
    | GotPhotographers (Result Api.Error (List Photographer))
    | OpenPhotographer Int (Maybe Photographer)
    | DialogName String
    | DialogUrl String
    | SavePhotographer
      -- selectKey when the dialog was opened: a reply to a dialog closed
      -- since belongs to no photo on screen.
    | SavedPhotographer Int (Result Api.Error Photographer)
    | UseExisting Photographer
    | CloseDialog
    | Focused


{-| Opens the file chooser for slot, for one file or many.
-}
pick : Slot -> Bool -> Msg
pick =
    Pick


tracker : Int -> String
tracker key =
    "upload-" ++ String.fromInt key


send : Upload -> Cmd Msg
send u =
    Api.upload (tracker u.key) u.file (Uploaded u.key)


update : Msg -> Model -> ( Model, Cmd Msg, List Out )
update msg model =
    case msg of
        Pick slot many ->
            ( model
            , if many then
                File.Select.files [ "image/*" ] (Picked slot)

              else
                File.Select.file [ "image/*" ] (\f -> Picked slot f [])
            , []
            )

        Picked slot f fs ->
            let
                files =
                    f :: fs

                new =
                    List.indexedMap
                        (\i file ->
                            { key = model.next + i
                            , slot = slot
                            , file = file
                            , sent = 0
                            , size = File.size file
                            , state =
                                if File.size file > maxUpload then
                                    UploadFailed (Api.Problems [ { code = "too_large", field = Nothing, photoId = Nothing } ])

                                else
                                    Sending
                            }
                        )
                        files

                sending =
                    List.filter (\u -> u.state == Sending) new

                -- One main photo and one poster: the newest choice wins, so
                -- an earlier one still on its way must not land after it.
                replaced =
                    if slot == Main || slot == Poster then
                        uploadsFor slot model

                    else
                        []
            in
            ( { model
                | uploads = List.filter (\u -> not (List.member u.key (List.map .key replaced))) model.uploads ++ new
                , next = model.next + List.length new
                , announce =
                    case ( new, sending ) of
                        ( [ u ], [] ) ->
                            File.name u.file ++ ": " ++ Text.uploadFailure "too_large"

                        ( _, [] ) ->
                            Text.uploadFailure "too_large"

                        ( [ _ ], _ ) ->
                            "Laster opp " ++ File.name f ++ " …"

                        _ ->
                            "Laster opp " ++ String.fromInt (List.length sending) ++ " bilder …"
              }
            , Cmd.batch (List.map (\u -> Http.cancel (tracker u.key)) replaced ++ List.map send sending)
            , []
            )

        Progress key p ->
            ( mapUpload key
                (\u ->
                    case p of
                        Http.Sending s ->
                            { u
                                | sent = s.sent
                                , size = s.size
                                , state =
                                    if s.sent >= s.size then
                                        Checking

                                    else
                                        Sending
                            }

                        Http.Receiving _ ->
                            { u | state = Checking }
                )
                model
            , Cmd.none
            , []
            )

        Uploaded key result ->
            case ( List.filter (\u -> u.key == key) model.uploads, result ) of
                ( [ u ], Ok photo ) ->
                    -- A photo the server has seen before can be ready at once,
                    -- so the words follow its state, not the steps it skipped.
                    ( add [ photo ]
                        { model
                            | uploads = List.filter (\x -> x.key /= key) model.uploads
                            , announce =
                                File.name u.file
                                    ++ (if photo.status.state == Api.Ready then
                                            " er lastet opp, og bildet er klart."

                                        else
                                            " er lastet opp. Bildet klargjøres nå."
                                       )
                        }
                    , Cmd.none
                    , [ Added u.slot photo ]
                    )

                ( [ u ], Err e ) ->
                    ( mapUpload key (\x -> { x | state = UploadFailed e }) { model | announce = File.name u.file ++ ": " ++ uploadError e }
                    , Cmd.none
                    , []
                    )

                _ ->
                    -- Cancelled or dismissed meanwhile.
                    ( model, Cmd.none, [] )

        Cancel key ->
            ( { model | uploads = List.filter (\u -> u.key /= key) model.uploads, announce = "Opplastingen er avbrutt." }
            , Http.cancel (tracker key)
            , []
            )

        Retry key ->
            case List.filter (\u -> u.key == key) model.uploads of
                [ u ] ->
                    ( mapUpload key (\x -> { x | state = Sending, sent = 0 }) { model | announce = "Prøver igjen med " ++ File.name u.file ++ " …" }
                    , send u
                    , []
                    )

                _ ->
                    ( model, Cmd.none, [] )

        Dismiss key ->
            ( { model | uploads = List.filter (\u -> u.key /= key) model.uploads }, Cmd.none, [] )

        Poll ->
            case pendingIds model of
                [] ->
                    ( model, Cmd.none, [] )

                ids ->
                    let
                        asked =
                            List.take 100 ids
                    in
                    ( { model | polling = True, newer = [] }, Api.getStatuses asked (GotStatuses asked), [] )

        GotStatuses asked (Ok answered) ->
            let
                -- A photo left out of the answer was deleted elsewhere; asking
                -- on would never end, and keep the photos after it waiting.
                gone id =
                    Dict.get id model.photos
                        |> Maybe.map (\p -> ( id, p.status |> (\s -> { s | state = Api.Failed "not_found" }) ))

                statuses =
                    Dict.union answered (Dict.fromList (List.filterMap gone asked))
                        |> Dict.filter (\id _ -> not (List.member id model.newer))

                changed =
                    Dict.toList statuses
                        |> List.filterMap
                            (\( id, s ) ->
                                Dict.get id model.photos
                                    |> Maybe.andThen
                                        (\p ->
                                            if p.status.state /= s.state then
                                                Just ( p, s )

                                            else
                                                Nothing
                                        )
                            )

                announce =
                    changed
                        |> List.map
                            (\( p, s ) ->
                                case s.state of
                                    Api.Ready ->
                                        name p ++ " er klart."

                                    Api.Failed reason ->
                                        name p ++ ": " ++ Text.photoFailure reason

                                    Api.Preparing ->
                                        ""
                            )
                        |> String.join " "
            in
            ( { model
                | polling = False
                , photos = Dict.foldl (\id s -> Dict.update id (Maybe.map (\p -> { p | status = s }))) model.photos statuses
                , announce =
                    if announce == "" then
                        model.announce

                    else
                        announce
              }
            , Cmd.none
            , []
            )

        GotStatuses _ (Err _) ->
            -- The next tick asks again; a phone on a weak network catches up.
            ( { model | polling = False }, Cmd.none, [] )

        Prepare id ->
            ( setStatus id (\s -> { s | state = Api.Preparing }) { model | newer = arrived [ id ] model }
            , Api.prepare id (Prepared id)
            , []
            )

        Prepared id (Ok s) ->
            ( setStatus id (always s) model, Cmd.none, [] )

        Prepared id (Err _) ->
            ( setStatus id (\s -> { s | state = Api.Failed "internal" }) model, Cmd.none, [] )

        GotPhotographers (Ok list) ->
            ( { model | photographers = merge list model.photographers, photographersFailed = False }, Cmd.none, [] )

        GotPhotographers (Err _) ->
            ( { model | photographersFailed = True }, Cmd.none, [] )

        OpenPhotographer photoId existing ->
            ( { model
                | dialog =
                    Just
                        { forPhoto = photoId
                        , editing = Maybe.map .id existing
                        , name = existing |> Maybe.map .name |> Maybe.withDefault ""
                        , url = existing |> Maybe.map .url |> Maybe.withDefault ""
                        , saving = False
                        , error = Nothing
                        }
                , selectKey = model.selectKey + 1
              }
            , if model.photographersFailed then
                Api.getPhotographers GotPhotographers

              else
                Cmd.none
            , []
            )

        DialogName s ->
            ( editDialog (\d -> { d | name = s }) model, Cmd.none, [] )

        DialogUrl s ->
            ( editDialog (\d -> { d | url = s }) model, Cmd.none, [] )

        SavePhotographer ->
            case model.dialog of
                Just d ->
                    let
                        body =
                            { name = String.trim d.name, url = String.trim d.url }
                    in
                    ( mapDialog (\x -> { x | saving = True, error = Nothing }) model
                    , case d.editing of
                        Just id ->
                            Api.updatePhotographer id body (SavedPhotographer model.selectKey)

                        Nothing ->
                            Api.createPhotographer body (SavedPhotographer model.selectKey)
                    , []
                    )

                Nothing ->
                    ( model, Cmd.none, [] )

        SavedPhotographer key (Ok ph) ->
            let
                known =
                    { model | photographers = merge [ ph ] model.photographers }
            in
            case model.dialog of
                Just d ->
                    if key /= model.selectKey then
                        ( known, Cmd.none, [] )

                    else
                        ( { known
                            | dialog = Nothing
                            , announce =
                                if d.editing == Nothing then
                                    ph.name ++ " er lagt til som fotograf."

                                else
                                    ph.name ++ " er lagret. Endringen gjelder alle bildene til denne fotografen."
                          }
                        , focusSelect d.forPhoto
                        , if d.editing == Nothing then
                            [ Credit d.forPhoto (Just ph.id) ]

                          else
                            []
                        )

                Nothing ->
                    ( known, Cmd.none, [] )

        SavedPhotographer key (Err e) ->
            if key == model.selectKey then
                ( mapDialog (\d -> { d | saving = False, error = Just e }) model, Cmd.none, [] )

            else
                ( model, Cmd.none, [] )

        UseExisting ph ->
            case model.dialog of
                Just d ->
                    ( { model | dialog = Nothing, photographers = merge [ ph ] model.photographers }
                    , focusSelect d.forPhoto
                    , [ Credit d.forPhoto (Just ph.id) ]
                    )

                Nothing ->
                    ( model, Cmd.none, [] )

        CloseDialog ->
            if Maybe.map .saving model.dialog == Just True then
                -- Its answer closes it: closed now, she would take the
                -- save that still lands as undone.
                ( model, Cmd.none, [] )

            else
                ( { model | dialog = Nothing }
                , model.dialog |> Maybe.map (.forPhoto >> focusSelect) |> Maybe.withDefault Cmd.none
                , []
                )

        Focused ->
            ( model, Cmd.none, [] )


name : Photo -> String
name p =
    if String.trim p.alt == "" then
        "Bildet"

    else
        "Bildet «" ++ p.alt ++ "»"


focusSelect : Int -> Cmd Msg
focusSelect photoId =
    Task.attempt (\_ -> Focused) (Dom.focus (selectId photoId))


selectId : Int -> String
selectId photoId =
    "fotograf-" ++ String.fromInt photoId


merge : List Photographer -> List Photographer -> List Photographer
merge new old =
    List.foldl
        (\ph acc ->
            if List.any (\x -> x.id == ph.id) acc then
                List.map
                    (\x ->
                        if x.id == ph.id then
                            ph

                        else
                            x
                    )
                    acc

            else
                acc ++ [ ph ]
        )
        old
        new
        |> List.sortBy (.name >> String.toLower)


mapUpload : Int -> (Upload -> Upload) -> Model -> Model
mapUpload key f model =
    { model
        | uploads =
            List.map
                (\u ->
                    if u.key == key then
                        f u

                    else
                        u
                )
                model.uploads
    }


mapDialog : (Dialog -> Dialog) -> Model -> Model
mapDialog f model =
    { model | dialog = Maybe.map f model.dialog }


{-| A change to the fields, refused while they are being saved: the answer
would close the dialog over it.
-}
editDialog : (Dialog -> Dialog) -> Model -> Model
editDialog f =
    mapDialog
        (\d ->
            if d.saving then
                d

            else
                f d
        )


setStatus : Int -> (PhotoStatus -> PhotoStatus) -> Model -> Model
setStatus id f model =
    { model | photos = Dict.update id (Maybe.map (\p -> { p | status = f p.status })) model.photos }


subscriptions : Model -> Sub Msg
subscriptions model =
    Sub.batch
        ((if List.isEmpty (pendingIds model) || model.polling then
            Sub.none

          else
            Time.every 2000 (\_ -> Poll)
         )
            :: List.map (\u -> Http.track (tracker u.key) (Progress u.key)) (List.filter (\u -> u.state == Sending) model.uploads)
        )



-- VIEW


uploadError : Api.Error -> String
uploadError e =
    case e of
        Api.Problems (p :: _) ->
            Text.uploadFailure p.code

        Api.Network ->
            "Mistet kontakten med serveren. Trykk «Prøv igjen», så sendes bildet på nytt."

        _ ->
            Text.uploadFailure ""


{-| One row per upload in flight or failed: what is happening, and what she
can do about it.
-}
uploadRow : (Msg -> msg) -> Upload -> Html msg
uploadRow toMsg u =
    let
        pct =
            if u.size > 0 then
                u.sent * 100 // u.size

            else
                0
    in
    div [ class "flex flex-col gap-2 p-3 rounded-lg border border-brown bg-white", A.attribute "data-upload" (File.name u.file) ]
        [ p [ class "font-bold break-all" ] [ text (File.name u.file) ]
        , case u.state of
            Sending ->
                div [ class "flex flex-col gap-2" ]
                    [ Ui.progress ("Laster opp … " ++ String.fromInt pct ++ " %") u.sent (max 1 u.size)
                    , div [] [ Ui.secondaryButton [] (toMsg (Cancel u.key)) "Avbryt" ]
                    ]

            Checking ->
                -- The answer can hang on a dropped connection, and the
                -- event's save waits for it.
                div [ class "flex flex-col gap-2" ]
                    [ Ui.spinnerText "Sjekker bildet …"
                    , div [] [ Ui.secondaryButton [] (toMsg (Cancel u.key)) "Avbryt" ]
                    ]

            UploadFailed e ->
                div [ class "flex flex-col gap-2" ]
                    [ Ui.errorText ("opplasting-" ++ String.fromInt u.key) [ uploadError e ]
                    , div [ class "flex flex-wrap gap-2" ]
                        [ case e of
                            Api.Problems _ ->
                                text ""

                            _ ->
                                Ui.primaryButton [] (toMsg (Retry u.key)) "Prøv igjen"
                        , Ui.secondaryButton [] (toMsg (Dismiss u.key)) "Fjern"
                        ]
                    ]
        ]


{-| The photo's own state once it is on the server.
-}
statusView : (Msg -> msg) -> Photo -> Html msg
statusView toMsg photo =
    let
        s =
            photo.status
    in
    div [ class "flex flex-col gap-1", A.attribute "data-photo-status" (stateName s.state) ]
        (case s.state of
            Api.Ready ->
                [ p [ class "flex items-center gap-2 text-mork-eukalyptus font-bold" ]
                    [ span [ A.attribute "aria-hidden" "true" ] [ text "✓" ], text "Bildet er klart" ]
                ]

            Api.Failed reason ->
                [ Ui.errorText ("bildefeil-" ++ String.fromInt photo.id) [ Text.photoFailure reason ]

                -- Trying again only helps when the server, not the file, failed.
                , if List.member reason [ "damaged", "too_small", "unsupported_type", "too_large", "too_many_pixels", "missing_original", "not_found" ] then
                    text ""

                  else
                    div [] [ Ui.secondaryButton [] (toMsg (Prepare photo.id)) "Prøv igjen" ]
                ]

            Api.Preparing ->
                [ if s.total > 0 then
                    Ui.progress ("Klargjør bildet … " ++ String.fromInt s.done ++ " av " ++ String.fromInt s.total) s.done s.total

                  else
                    Ui.spinnerText "Klargjør bildet …"
                , Ui.help [] "Du kan fortsette å skrive mens bildet gjøres klart."
                ]
        )


{-| The state as the server names it, for tests to find.
-}
stateName : Api.State -> String
stateName state =
    case state of
        Api.Preparing ->
            "preparing"

        Api.Ready ->
            "ready"

        Api.Failed _ ->
            "failed"


{-| For a gallery or extra photo narrower than the lightbox's largest frame.
It is shown smaller there, not stretched, so this is said calmly.
-}
sizeNote : Photo -> Html msg
sizeNote photo =
    if photo.quality.full.soft then
        Ui.verdict "info" [] [ Text.shownSmaller ]

    else
        text ""


{-| The photo, or a calm placeholder until the server has made its preview.
-}
image : List (Html.Attribute msg) -> Photo -> Html msg
image attrs photo =
    if photo.status.previewReady then
        img (A.src photo.thumbUrl :: A.alt photo.alt :: class "object-cover bg-kalk/40" :: attrs) []

    else
        div (class "flex items-center justify-center bg-kalk/40 text-center text-sm p-2" :: attrs)
            [ text
                (if isPending photo then
                    "Bildet klargjøres …"

                 else
                    "Ingen forhåndsvisning"
                )
            ]


isFailed : Photo -> Bool
isFailed photo =
    case photo.status.state of
        Api.Failed _ ->
            True

        _ ->
            False


photographer : Model -> Maybe Int -> Maybe Photographer
photographer model id =
    id |> Maybe.andThen (\i -> List.filter (\ph -> ph.id == i) model.photographers |> List.head)


{-| The photographer picker for one photo: a choice of the known
photographers, "new" in the same list, and a button to correct the chosen one.
-}
photographerField : { photoId : Int, selected : Maybe Int, onSelect : Maybe Int -> msg, toMsg : Msg -> msg } -> Model -> Html msg
photographerField c model =
    let
        id =
            selectId c.photoId

        chosen =
            photographer model c.selected

        choose v =
            if v == "ny" then
                c.toMsg (OpenPhotographer c.photoId Nothing)

            else
                c.onSelect (String.toInt v)
    in
    div [ class "flex flex-col gap-1.5" ]
        [ label [ A.for id, class "font-bold text-lg" ] [ text "Fotograf (valgfritt)" ]
        , div [ class "flex flex-wrap gap-2 items-center" ]
            [ Keyed.node "div"
                [ class "flex-1 min-w-48" ]
                [ ( String.fromInt model.selectKey
                  , Html.select
                        [ A.id id
                        , onInput choose
                        , class "w-full min-h-12 px-3 rounded-lg border-2 border-brown-text bg-white text-sort text-lg focus-visible:outline-3 focus-visible:outline-offset-1 focus-visible:outline-sort"
                        ]
                        (option [ A.value "", A.selected (c.selected == Nothing) ] [ text "Ingen fotograf" ]
                            :: List.map
                                (\ph -> option [ A.value (String.fromInt ph.id), A.selected (c.selected == Just ph.id) ] [ text ph.name ])
                                model.photographers
                            ++ [ option [ A.value "ny" ] [ text "Ny fotograf …" ] ]
                        )
                  )
                ]
            , case chosen of
                Just ph ->
                    Ui.quietButton [ A.attribute "aria-label" ("Rett navn eller lenke for " ++ ph.name) ] (c.toMsg (OpenPhotographer c.photoId (Just ph))) "Rett navn eller lenke"

                Nothing ->
                    text ""
            ]
        , case chosen of
            Just ph ->
                Ui.help []
                    (if ph.url == "" then
                        "Vises som «Foto: " ++ ph.name ++ "»."

                     else
                        "Vises som «Foto: " ++ ph.name ++ "», med lenke til " ++ ph.url ++ "."
                    )

            Nothing ->
                text ""
        , if model.photographersFailed then
            Ui.help [] "Klarte ikke å hente listen over fotografer. Velg «Ny fotograf …» for å prøve igjen."

          else
            text ""
        ]


dialog : (Msg -> msg) -> Model -> Html msg
dialog toMsg model =
    case model.dialog of
        Nothing ->
            text ""

        Just d ->
            let
                problems =
                    case d.error of
                        Just (Api.Problems ps) ->
                            ps

                        _ ->
                            []

                errorsFor f =
                    problems |> List.filter (\pr -> pr.field == Just f) |> List.map Text.problem
            in
            Html.map toMsg <|
                Ui.modal
                    { id = "fotograf-dialog"
                    , title =
                        if d.editing == Nothing then
                            "Ny fotograf"

                        else
                            "Rett fotografen"
                    , onClose = CloseDialog
                    , wide = False
                    }
                    [ if d.editing == Nothing then
                        Ui.help [] "Fotografen kan brukes igjen på andre bilder."

                      else
                        Ui.help [] "Endringen gjelder alle bildene til denne fotografen."
                    , Ui.field
                        { id = "fotograf-navn"
                        , label = "Navn"
                        , help = ""
                        , errors = errorsFor "name"
                        , control = Ui.input [ A.value d.name, onInput DialogName, A.readonly d.saving, A.autofocus True, A.attribute "autocomplete" "off" ]
                        }
                    , Ui.field
                        { id = "fotograf-lenke"
                        , label = "Lenke til fotografen (valgfritt)"
                        , help = "For eksempel nettsiden eller Instagram-siden. Lim inn hele adressen."
                        , errors = errorsFor "url"
                        , control = Ui.input [ A.value d.url, onInput DialogUrl, A.readonly d.saving, A.type_ "url", A.attribute "inputmode" "url" ]
                        }
                    , case d.error of
                        Just (Api.NameTaken existing) ->
                            Ui.notice "error"
                                [ p [] [ text ("Det finnes allerede en fotograf som heter «" ++ existing.name ++ "».") ]
                                , div [] [ Ui.primaryButton [] (UseExisting existing) ("Bruk «" ++ existing.name ++ "»") ]
                                ]

                        Just (Api.Problems _) ->
                            text ""

                        Just e ->
                            Ui.notice "error" [ p [] [ text (Text.error e) ] ]

                        Nothing ->
                            text ""
                    , div [ class "flex flex-wrap gap-3 justify-end" ]
                        [ Ui.secondaryButton [ A.disabled d.saving ] CloseDialog "Avbryt"
                        , Ui.primaryButton [ A.disabled d.saving ]
                            SavePhotographer
                            (if d.saving then
                                "Lagrer …"

                             else
                                "Lagre fotografen"
                            )
                        ]
                    ]


{-| A one-line summary over several uploads and photos, for the gallery.
-}
busySummary : List Photo -> Model -> String
busySummary photos model =
    let
        count f =
            List.length (List.filter f model.uploads)

        sending =
            count (\u -> u.state == Sending || u.state == Checking)

        failedUploads =
            count
                (\u ->
                    case u.state of
                        UploadFailed _ ->
                            True

                        _ ->
                            False
                )

        preparing =
            List.length (List.filter isPending photos)

        failed =
            List.length (List.filter isFailed photos)

        part n one many =
            if n == 0 then
                []

            else if n == 1 then
                [ one ]

            else
                [ String.fromInt n ++ " " ++ many ]
    in
    String.join ", "
        (part sending "1 bilde lastes opp" "bilder lastes opp"
            ++ part preparing "1 bilde klargjøres" "bilder klargjøres"
            ++ part (failed + failedUploads) "1 bilde trenger hjelp (se under)" "bilder trenger hjelp (se under)"
        )


liveRegion : Model -> Html msg
liveRegion model =
    Ui.liveRegion model.announce
